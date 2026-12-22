package interfaces

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/application"
	"github.com/drawbit/backend/internal/modules/ai/domain"
	auth "github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/go-chi/chi/v5"
)

type stubGen struct{}

func (stubGen) Generate(context.Context, domain.ProviderRequest) (domain.ProviderResponse, error) {
	return domain.ProviderResponse{Content: `{"mermaid":"flowchart LR\nA-->B","markdown":"## Flow","answer":"Done."}`}, nil
}

type stubStore struct{}

func (stubStore) Admit(context.Context, string, domain.GenerateRequest, [32]byte, int, time.Time) (domain.AdmissionResult, error) {
	return domain.AdmissionResult{Outcome: domain.AdmissionGranted, AdmissionMonth: "2026-12", Credits: domain.CreditState{Remaining: 3, Limit: 10}}, nil
}
func (stubStore) Complete(context.Context, string, string, string, int, domain.GenerateResponse, time.Time) (domain.CreditState, error) {
	return domain.CreditState{Remaining: 2, Limit: 10}, nil
}
func (stubStore) Fail(context.Context, string, string, string, time.Time) error { return nil }

type stubLimiter struct {
	err   error
	retry time.Duration
}

func (l stubLimiter) Acquire(context.Context, string) (func(), time.Duration, error) {
	return func() {}, l.retry, l.err
}

func makeRouter(limiter application.Limiter) http.Handler {
	cfg := config.AIConfig{
		Enabled:                 true,
		OpenRouterAPIKey:        "k",
		OpenRouterModel:         "openrouter/free",
		MaxOutputTokensDiagram:  1000,
		MaxOutputTokensSketch:   1000,
		MaxOutputTokensNodeDocs: 1000,
		RequestDeadline:         5 * time.Second,
		ProviderTimeout:         3 * time.Second,
	}
	svc := application.NewService(cfg, 10, stubGen{}, stubStore{}, limiter)
	h := NewHandler(svc)
	r := chi.NewRouter()
	h.RegisterRoutes(r, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), auth.ContextKeyUserID, "user-1")))
		})
	})
	return r
}

func TestHandlerValidationHeadersAndRetryAfter(t *testing.T) {
	router := makeRouter(stubLimiter{})

	// 415 unsupported media type
	req := httptest.NewRequest(http.MethodPost, "/ai/generate", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 415 with no-store, got %d (%q)", rec.Code, rec.Header().Get("Cache-Control"))
	}

	// 413 payload too large
	oversized := `{"requestId":"550e8400-e29b-41d4-a716-446655440000","mode":"diagram","prompt":"` + strings.Repeat("a", domain.MaxRequestBodyBytes+100) + `"}`
	req = httptest.NewRequest(http.MethodPost, "/ai/generate", strings.NewReader(oversized))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %d", rec.Code)
	}

	// 400 unknown field rejected
	req = httptest.NewRequest(http.MethodPost, "/ai/generate", strings.NewReader(`{"requestId":"550e8400-e29b-41d4-a716-446655440000","mode":"diagram","prompt":"hi","model":"override"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown field, got %d", rec.Code)
	}

	// 400 trailing JSON rejected
	req = httptest.NewRequest(http.MethodPost, "/ai/generate", strings.NewReader(`{"requestId":"550e8400-e29b-41d4-a716-446655440000","mode":"diagram","prompt":"hi"}{}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for trailing json, got %d", rec.Code)
	}

	// 200 success
	req = httptest.NewRequest(http.MethodPost, "/ai/generate", bytes.NewBufferString(`{"requestId":"550e8400-e29b-41d4-a716-446655440000","mode":"diagram","prompt":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(rec.Body.String(), `"creditsRemaining":2`) {
		t.Fatalf("unexpected 200 response: %d %s", rec.Code, rec.Body.String())
	}

	// 429 includes bounded Retry-After
	limitedRouter := makeRouter(stubLimiter{err: domain.ErrRateLimited(domain.CodeRateLimited, "wait"), retry: 9999 * time.Second})
	req = httptest.NewRequest(http.MethodPost, "/ai/generate", strings.NewReader(`{"requestId":"550e8400-e29b-41d4-a716-446655440000","mode":"diagram","prompt":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	limitedRouter.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "3600" {
		t.Fatalf("expected 429 with bounded Retry-After=3600, got %d %q", rec.Code, rec.Header().Get("Retry-After"))
	}
}
