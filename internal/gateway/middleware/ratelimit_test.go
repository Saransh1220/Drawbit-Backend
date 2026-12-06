package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRateLimitUsesConnectionAddress(t *testing.T) {
	handler := NewIPRateLimiter(0, 1).Limit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	request := func(peer, forwarded string) int {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = peer
		req.Header.Set("X-Forwarded-For", forwarded)
		req.Header.Set("X-Real-IP", forwarded)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}
	if first, repeat, other := request("[2001:db8::1]:1000", "192.0.2.2"), request("[2001:db8::1]:9999", "192.0.2.3"), request("[2001:db8::2]:1000", "192.0.2.2"); first != 204 || repeat != 429 || other != 204 {
		t.Fatalf("unexpected rate limit results: %d %d %d", first, repeat, other)
	}
}
