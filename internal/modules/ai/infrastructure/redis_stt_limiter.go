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
	sttSingleFlightTTL = 25 * time.Second
	sttConcurrencyTTL  = 25 * time.Second
)

var sttAcquireLua = redis.NewScript(`
local userSlotKey   = KEYS[1]
local concKey       = KEYS[2]
local userMinKey    = KEYS[3]
local userDayKey    = KEYS[4]
local globalMinKey  = KEYS[5]
local globalDayKey  = KEYS[6]

local nowMs         = tonumber(ARGV[1])
local slotTTLms     = tonumber(ARGV[2])
local concTTLms     = tonumber(ARGV[3])
local maxConc       = tonumber(ARGV[4])
local userMinLimit  = tonumber(ARGV[5])
local userDayLimit  = tonumber(ARGV[6])
local globalMinLim  = tonumber(ARGV[7])
local globalDayLim  = tonumber(ARGV[8])
local memberID      = ARGV[9]

redis.call('ZREMRANGEBYSCORE', concKey, '-inf', nowMs)

if redis.call('EXISTS', userSlotKey) == 1 then
  local ttl = math.max(1, math.ceil(redis.call('PTTL', userSlotKey) / 1000))
  return {0, 'concurrency_user', ttl}
end

local active = redis.call('ZCARD', concKey)
if active >= maxConc then
  return {0, 'concurrency_global', 3}
end

local userMin = tonumber(redis.call('GET', userMinKey) or '0')
if userMin >= userMinLimit then
  local ttl = math.max(1, redis.call('TTL', userMinKey))
  return {0, 'rate_user_min', ttl}
end

local userDay = tonumber(redis.call('GET', userDayKey) or '0')
if userDay >= userDayLimit then
  local ttl = math.max(1, redis.call('TTL', userDayKey))
  return {0, 'rate_user_day', ttl}
end

local globalMin = tonumber(redis.call('GET', globalMinKey) or '0')
if globalMin >= globalMinLim then
  local ttl = math.max(1, redis.call('TTL', globalMinKey))
  return {0, 'rate_global_min', ttl}
end

local globalDay = tonumber(redis.call('GET', globalDayKey) or '0')
if globalDay >= globalDayLim then
  local ttl = math.max(1, redis.call('TTL', globalDayKey))
  return {0, 'rate_global_day', ttl}
end

redis.call('SET', userSlotKey, memberID, 'PX', slotTTLms)
redis.call('ZADD', concKey, nowMs + concTTLms, memberID)
redis.call('PEXPIRE', concKey, concTTLms * 2)

local um = redis.call('INCR', userMinKey)
if um == 1 then redis.call('EXPIRE', userMinKey, 65) end

local ud = redis.call('INCR', userDayKey)
if ud == 1 then redis.call('EXPIRE', userDayKey, 86460) end

local gm = redis.call('INCR', globalMinKey)
if gm == 1 then redis.call('EXPIRE', globalMinKey, 65) end

local gd = redis.call('INCR', globalDayKey)
if gd == 1 then redis.call('EXPIRE', globalDayKey, 86460) end

return {1, 'ok', 0}
`)

type RedisSTTLimiter struct {
	client *redis.Client
	cfg    config.STTConfig
	now    func() time.Time
}

func NewRedisSTTLimiter(client *redis.Client, cfg config.STTConfig) *RedisSTTLimiter {
	return &RedisSTTLimiter{
		client: client,
		cfg:    cfg,
		now:    func() time.Time { return time.Now().UTC() },
	}
}

func (l *RedisSTTLimiter) Acquire(ctx context.Context, userID string) (func(), time.Duration, error) {
	if l.client == nil {
		return nil, 0, domain.ErrLimiterUnavailable()
	}
	now := l.now().UTC()
	minuteBucket := now.Format("200601021504")
	dayBucket := now.Format("20060102")

	userSlotKey := fmt.Sprintf("ai:stt:slot:user:%s", userID)
	concKey := "ai:stt:conc:global"
	userMinKey := fmt.Sprintf("ai:stt:rl:u:%s:m:%s", userID, minuteBucket)
	userDayKey := fmt.Sprintf("ai:stt:rl:u:%s:d:%s", userID, dayBucket)
	globalMinKey := fmt.Sprintf("ai:stt:rl:global:m:%s", minuteBucket)
	globalDayKey := fmt.Sprintf("ai:stt:rl:global:d:%s", dayBucket)
	memberID := uuid.NewString()

	res, err := sttAcquireLua.Run(ctx, l.client,
		[]string{userSlotKey, concKey, userMinKey, userDayKey, globalMinKey, globalDayKey},
		now.UnixMilli(),
		sttSingleFlightTTL.Milliseconds(),
		sttConcurrencyTTL.Milliseconds(),
		l.cfg.GlobalConcurrency,
		l.cfg.PerAccountPerMinute,
		l.cfg.PerAccountPerDay,
		l.cfg.GlobalPerMinute,
		l.cfg.GlobalPerDay,
		memberID,
	).Slice()
	if err != nil || len(res) < 3 {
		// Fail-closed for STT admission only; unrelated routes remain available.
		return nil, 0, domain.ErrLimiterUnavailable()
	}

	allowed, _ := res[0].(int64)
	reason, _ := res[1].(string)
	ttlSec, _ := res[2].(int64)
	retryAfter := boundSeconds(ttlSec)

	if allowed != 1 {
		switch reason {
		case "concurrency_user":
			return nil, retryAfter, domain.ErrRateLimited(domain.CodeConcurrencyLimited, "A voice transcription is already running for your account.")
		case "concurrency_global":
			return nil, retryAfter, domain.ErrRateLimited(domain.CodeConcurrencyLimited, "Voice transcription is busy. Please try again shortly.")
		default:
			return nil, retryAfter, domain.ErrRateLimited(domain.CodeRateLimited, "Voice input rate limit reached. Please try again shortly.")
		}
	}

	release := func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = releaseLua.Run(releaseCtx, l.client, []string{userSlotKey, concKey}, memberID).Err()
	}
	return release, 0, nil
}
