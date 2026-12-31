package interfaces

import (
	"sync"
	"time"
)

type rateBucket struct {
	count   int
	resetAt time.Time
}

// perAccountLimiter enforces simple bounded fixed-window limits on non-AI interview endpoints.
type perAccountLimiter struct {
	mu      sync.Mutex
	buckets map[string]rateBucket
	now     func() time.Time
	lastGC  time.Time
}

func newPerAccountLimiter() *perAccountLimiter {
	now := time.Now().UTC()
	return &perAccountLimiter{
		buckets: make(map[string]rateBucket),
		now:     func() time.Time { return time.Now().UTC() },
		lastGC:  now,
	}
}

func (l *perAccountLimiter) allow(userID, group string, limit int, window time.Duration) (bool, time.Duration) {
	if userID == "" {
		return true, 0
	}
	now := l.now()
	key := group + ":" + userID

	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.lastGC) >= 2*time.Minute && len(l.buckets) > 256 {
		for k, b := range l.buckets {
			if !b.resetAt.After(now) {
				delete(l.buckets, k)
			}
		}
		l.lastGC = now
	}

	b, ok := l.buckets[key]
	if !ok || !b.resetAt.After(now) {
		l.buckets[key] = rateBucket{count: 1, resetAt: now.Add(window)}
		return true, 0
	}
	if b.count >= limit {
		return false, b.resetAt.Sub(now)
	}
	b.count++
	l.buckets[key] = b
	return true, 0
}
