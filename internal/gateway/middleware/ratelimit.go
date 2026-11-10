package middleware

import (
	"net/http"
	"strings"
	"sync"
	"time"

	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
)

type clientVisitor struct {
	tokens    float64
	lastSeen  time.Time
}

// IPRateLimiter provides a token-bucket rate limiter per IP address.
type IPRateLimiter struct {
	mu       sync.Mutex
	visitors map[string]*clientVisitor
	rate     float64 // tokens added per second
	capacity float64 // maximum bucket burst capacity
}

// NewIPRateLimiter creates a rate limiter with the given rate (requests/sec) and burst capacity.
func NewIPRateLimiter(rate float64, capacity float64) *IPRateLimiter {
	limiter := &IPRateLimiter{
		visitors: make(map[string]*clientVisitor),
		rate:     rate,
		capacity: capacity,
	}

	// Background cleanup of stale IP records every 5 minutes
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		for range ticker.C {
			limiter.mu.Lock()
			for ip, v := range limiter.visitors {
				if time.Since(v.lastSeen) > 10*time.Minute {
					delete(limiter.visitors, ip)
				}
			}
			limiter.mu.Unlock()
		}
	}()

	return limiter
}

// Limit returns a middleware that limits requests by client IP.
func (rl *IPRateLimiter) Limit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := getIP(r)

		rl.mu.Lock()
		v, exists := rl.visitors[ip]
		now := time.Now()

		if !exists {
			rl.visitors[ip] = &clientVisitor{
				tokens:   rl.capacity - 1,
				lastSeen: now,
			}
			rl.mu.Unlock()
			next.ServeHTTP(w, r)
			return
		}

		// Replenish tokens based on elapsed time
		elapsed := now.Sub(v.lastSeen).Seconds()
		v.tokens += elapsed * rl.rate
		if v.tokens > rl.capacity {
			v.tokens = rl.capacity
		}
		v.lastSeen = now

		if v.tokens < 1 {
			rl.mu.Unlock()
			response.Error(w, appErrors.NewTooManyRequests("too many requests, please slow down"))
			return
		}

		v.tokens--
		rl.mu.Unlock()

		next.ServeHTTP(w, r)
	})
}

func getIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		return strings.TrimSpace(parts[0])
	}
	if xri := r.Header.Get("X-Real-IP"); xri != "" {
		return strings.TrimSpace(xri)
	}
	parts := strings.Split(r.RemoteAddr, ":")
	return parts[0]
}
