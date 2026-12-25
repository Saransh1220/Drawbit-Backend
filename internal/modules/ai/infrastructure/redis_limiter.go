package infrastructure

import (
	"context"
	"fmt"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	// Keep Redis single-flight/concurrency leases at least as long as PostgreSQL's
	// pending lease (60s), so Nib (48s) and detailed notes (42s) never expire mid-flight.
	minAILeaseTTL       = domain.PendingLeaseTTL
	aiLeaseHeadroom     = 12 * time.Second
	maxModeDeadlineHint = 48 * time.Second
)

func leaseTTLForConfig(cfg config.AIConfig) time.Duration {
	effectiveDeadline := cfg.RequestDeadline
	if effectiveDeadline < maxModeDeadlineHint {
		effectiveDeadline = maxModeDeadlineHint
	}
	ttl := effectiveDeadline + aiLeaseHeadroom
	if ttl < minAILeaseTTL {
		return minAILeaseTTL
	}
	return ttl
}

var acquireLua = redis.NewScript(`
local userSlotKey   = KEYS[1]
local concKey       = KEYS[2]
local userMinKey    = KEYS[3]
local userHourKey   = KEYS[4]
local globalMinKey  = KEYS[5]

local nowMs         = tonumber(ARGV[1])
local slotTTLms     = tonumber(ARGV[2])
local concTTLms     = tonumber(ARGV[3])
local maxConc       = tonumber(ARGV[4])
local userMinLimit  = tonumber(ARGV[5])
local userHourLimit = tonumber(ARGV[6])
local globalMinLim  = tonumber(ARGV[7])
local memberID      = ARGV[8]

-- Remove expired concurrency leases
redis.call('ZREMRANGEBYSCORE', concKey, '-inf', nowMs)

-- Per-account single-flight slot
if redis.call('EXISTS', userSlotKey) == 1 then
  local ttl = math.max(1, math.ceil(redis.call('PTTL', userSlotKey) / 1000))
  return {0, 'concurrency_user', ttl}
end

-- Global concurrency semaphore
local active = redis.call('ZCARD', concKey)
if active >= maxConc then
  return {0, 'concurrency_global', 5}
end

-- Fixed-window counters
local userMin = tonumber(redis.call('GET', userMinKey) or '0')
if userMin >= userMinLimit then
  local ttl = math.max(1, redis.call('TTL', userMinKey))
  return {0, 'rate_user_min', ttl}
end

local userHour = tonumber(redis.call('GET', userHourKey) or '0')
if userHour >= userHourLimit then
  local ttl = math.max(1, redis.call('TTL', userHourKey))
  return {0, 'rate_user_hour', ttl}
end

local globalMin = tonumber(redis.call('GET', globalMinKey) or '0')
if globalMin >= globalMinLim then
  local ttl = math.max(1, redis.call('TTL', globalMinKey))
  return {0, 'rate_global_min', ttl}
end

-- Admit atomically
redis.call('SET', userSlotKey, memberID, 'PX', slotTTLms)
redis.call('ZADD', concKey, nowMs + concTTLms, memberID)
redis.call('PEXPIRE', concKey, concTTLms * 2)

local um = redis.call('INCR', userMinKey)
if um == 1 then redis.call('EXPIRE', userMinKey, 65) end

local uh = redis.call('INCR', userHourKey)
if uh == 1 then redis.call('EXPIRE', userHourKey, 3660) end

local gm = redis.call('INCR', globalMinKey)
if gm == 1 then redis.call('EXPIRE', globalMinKey, 65) end

return {1, 'ok', 0}
`)

var releaseLua = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  redis.call('DEL', KEYS[1])
end
redis.call('ZREM', KEYS[2], ARGV[1])
return 1
`)

type RedisLimiter struct {
	client *redis.Client
	cfg    config.AIConfig
	now    func() time.Time
}

func NewRedisLimiter(client *redis.Client, cfg config.AIConfig) *RedisLimiter {
	return &RedisLimiter{
		client: client,
		cfg:    cfg,
		now:    func() time.Time { return time.Now().UTC() },
	}
}

func (l *RedisLimiter) Acquire(ctx context.Context, userID string) (func(), time.Duration, error) {
	if l.client == nil {
		return nil, 0, domain.ErrLimiterUnavailable()
	}
	now := l.now().UTC()
	minuteBucket := now.Format("200601021504")
	hourBucket := now.Format("2006010215")

	userSlotKey := fmt.Sprintf("ai:slot:user:%s", userID)
	concKey := "ai:conc:global"
	userMinKey := fmt.Sprintf("ai:rl:u:%s:m:%s", userID, minuteBucket)
	userHourKey := fmt.Sprintf("ai:rl:u:%s:h:%s", userID, hourBucket)
	globalMinKey := fmt.Sprintf("ai:rl:global:m:%s", minuteBucket)
	memberID := uuid.NewString()
	leaseTTL := leaseTTLForConfig(l.cfg)

	res, err := acquireLua.Run(ctx, l.client,
		[]string{userSlotKey, concKey, userMinKey, userHourKey, globalMinKey},
		now.UnixMilli(),
		leaseTTL.Milliseconds(),
		leaseTTL.Milliseconds(),
		l.cfg.GlobalConcurrency,
		l.cfg.PerAccountPerMinute,
		l.cfg.PerAccountPerHour,
		l.cfg.GlobalPerMinute,
		memberID,
	).Slice()
	if err != nil || len(res) < 3 {
		// Fail-closed for AI admission only; unrelated API routes stay unaffected.
		return nil, 0, domain.ErrLimiterUnavailable()
	}

	allowed, _ := res[0].(int64)
	reason, _ := res[1].(string)
	ttlSec, _ := res[2].(int64)
	retryAfter := boundSeconds(ttlSec)

	if allowed != 1 {
		switch reason {
		case "concurrency_user":
			return nil, retryAfter, domain.ErrRateLimited(domain.CodeConcurrencyLimited, "Another AI request is already running for your account.")
		case "concurrency_global":
			return nil, retryAfter, domain.ErrRateLimited(domain.CodeConcurrencyLimited, "AI generation is busy. Please try again shortly.")
		default:
			return nil, retryAfter, domain.ErrRateLimited(domain.CodeRateLimited, "AI rate limit exceeded. Please try again shortly.")
		}
	}

	release := func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = releaseLua.Run(releaseCtx, l.client, []string{userSlotKey, concKey}, memberID).Err()
	}
	return release, 0, nil
}

func boundSeconds(sec int64) time.Duration {
	if sec < 1 {
		return time.Second
	}
	if sec > domain.MaxRetryAfterSeconds {
		return time.Duration(domain.MaxRetryAfterSeconds) * time.Second
	}
	return time.Duration(sec) * time.Second
}
