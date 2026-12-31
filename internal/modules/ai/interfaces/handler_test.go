package interfaces

import (
	"bytes"
	"context"
	"mime/multipart"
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

type stubTranscriber struct{}

func (stubTranscriber) Transcribe(context.Context, domain.TranscribeRequest) (domain.TranscribeResponse, error) {
	return domain.TranscribeResponse{Text: "Draw a webhook flow", Language: "en"}, nil
}

type stubEntitlement struct{ plus bool }

func (e stubEntitlement) HasActivePlus(context.Context, string) (bool, error) { return e.plus, nil }

func makeSTTRouter(sttEnabled bool) http.Handler {
	aiCfg := config.AIConfig{
		Enabled:                 true,
		OpenRouterAPIKey:        "k",
		OpenRouterModel:         "openrouter/free",
		MaxOutputTokensDiagram:  1000,
		MaxOutputTokensSketch:   1000,
		MaxOutputTokensNodeDocs: 1000,
		RequestDeadline:         5 * time.Second,
		ProviderTimeout:         3 * time.Second,
	}
	sttCfg := config.STTConfig{
		Enabled:             sttEnabled,
		GroqAPIKey:          "gsk_test",
		Model:               "whisper-large-v3-turbo",
		PerAccountPerMinute: 10,
		PerAccountPerDay:    100,
		GlobalPerMinute:     18,
		GlobalPerDay:        1800,
		GlobalConcurrency:   4,
		RequestDeadline:     5 * time.Second,
		ProviderTimeout:     3 * time.Second,
		MaxAudioBytes:       4096,
	}
	aiSvc := application.NewService(aiCfg, 10, stubGen{}, stubStore{}, stubLimiter{})
	sttSvc := application.NewTranscribeService(sttCfg, stubTranscriber{}, stubEntitlement{plus: true}, stubLimiter{})
	h := NewHandler(aiSvc, WithTranscribeService(sttSvc))
	r := chi.NewRouter()
	h.RegisterRoutes(r, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), auth.ContextKeyUserID, "user-1")))
		})
	})
	return r
}

func multipartUpload(t *testing.T, fields map[string]string, audio []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if audio != nil {
		part, err := mw.CreateFormFile("audio", "clip.webm")
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		_, _ = part.Write(audio)
	}
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	_ = mw.Close()
	return &buf, mw.FormDataContentType()
}

func TestCapabilitiesAndTranscribeHandler(t *testing.T) {
	// Capabilities reflects server flags
	disabledRouter := makeSTTRouter(false)
	req := httptest.NewRequest(http.MethodGet, "/ai/capabilities", nil)
	rec := httptest.NewRecorder()
	disabledRouter.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"sttEnabled":false`) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected disabled capabilities: %d %s", rec.Code, rec.Body.String())
	}

	router := makeSTTRouter(true)
	req = httptest.NewRequest(http.MethodGet, "/ai/capabilities", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"sttEnabled":true`) {
		t.Fatalf("unexpected enabled capabilities: %d %s", rec.Code, rec.Body.String())
	}

	// Rejects non-multipart requests
	req = httptest.NewRequest(http.MethodPost, "/ai/transcribe", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415, got %d", rec.Code)
	}

	validWebM := make([]byte, domain.MinAudioBytes+64)
	copy(validWebM, []byte{0x1A, 0x45, 0xDF, 0xA3})

	// Rejects unknown extra fields
	body, ct := multipartUpload(t, map[string]string{"model": "override"}, validWebM)
	req = httptest.NewRequest(http.MethodPost, "/ai/transcribe", body)
	req.Header.Set("Content-Type", ct)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for extra field, got %d", rec.Code)
	}

	// Rejects spoofed non-audio payload
	spoof := bytes.Repeat([]byte("A"), domain.MinAudioBytes+32)
	body, ct = multipartUpload(t, nil, spoof)
	req = httptest.NewRequest(http.MethodPost, "/ai/transcribe", body)
	req.Header.Set("Content-Type", ct)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for spoofed audio, got %d", rec.Code)
	}

	// Rejects oversized audio (> 4096 bytes in test config)
	huge := make([]byte, 5000)
	copy(huge, []byte{0x1A, 0x45, 0xDF, 0xA3})
	body, ct = multipartUpload(t, nil, huge)
	req = httptest.NewRequest(http.MethodPost, "/ai/transcribe", body)
	req.Header.Set("Content-Type", ct)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized audio, got %d", rec.Code)
	}

	// Valid upload succeeds with no-store
	body, ct = multipartUpload(t, map[string]string{"language": "en-US"}, validWebM)
	req = httptest.NewRequest(http.MethodPost, "/ai/transcribe", body)
	req.Header.Set("Content-Type", ct)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(rec.Body.String(), `"Draw a webhook flow"`) {
		t.Fatalf("unexpected 200 transcribe response: %d %s", rec.Code, rec.Body.String())
	}
}

type streamFailStore struct {
	stubStore
	completeErr error
}

func (s streamFailStore) Complete(context.Context, string, string, string, int, domain.GenerateResponse, time.Time) (domain.CreditState, error) {
	return domain.CreditState{}, s.completeErr
}

type streamStubGen struct{}

func (streamStubGen) Generate(context.Context, domain.ProviderRequest) (domain.ProviderResponse, error) {
	return domain.ProviderResponse{}, nil
}

func (streamStubGen) Stream(_ context.Context, _ domain.ProviderRequest, emit func(string) error) (domain.ProviderResponse, error) {
	if err := emit("hello"); err != nil {
		return domain.ProviderResponse{}, err
	}
	return domain.ProviderResponse{Content: "hello", FinishReason: "stop"}, nil
}

func TestStreamRetryAfterBoundAndMidStreamFailureCodes(t *testing.T) {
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
	mount := func(svc *application.Service) http.Handler {
		h := NewHandler(svc)
		r := chi.NewRouter()
		h.RegisterRoutes(r, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), auth.ContextKeyUserID, "user-1")))
			})
		})
		return r
	}

	// Pre-stream 429 on /ai/stream bounds Retry-After to 3600.
	limitedSvc := application.NewService(cfg, 10, streamStubGen{}, stubStore{}, stubLimiter{err: domain.ErrRateLimited(domain.CodeRateLimited, "wait"), retry: 9999 * time.Second})
	limitedRouter := mount(limitedSvc)
	req := httptest.NewRequest(http.MethodPost, "/ai/stream", strings.NewReader(`{"requestId":"550e8400-e29b-41d4-a716-446655440000","mode":"diagram","prompt":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	limitedRouter.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "3600" {
		t.Fatalf("expected bounded Retry-After=3600 on stream 429, got %d %q", rec.Code, rec.Header().Get("Retry-After"))
	}

	// Mid-stream AI_CREDITS_EXHAUSTED forwards safe code, message, and creditsResetAt details.
	resetAt := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	svc := application.NewService(cfg, 10, streamStubGen{}, streamFailStore{completeErr: domain.ErrCreditsExhausted(10, resetAt)}, stubLimiter{})
	r := mount(svc)
	body := `{"requestId":"550e8400-e29b-41d4-a716-446655440000","mode":"node_docs","prompt":"Explain","selectedNodeIds":["n1"],"nodes":[{"id":"n1","label":"API","type":"rectangle"}]}`
	req = httptest.NewRequest(http.MethodPost, "/ai/stream", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	respBody := rec.Body.String()
	if !strings.Contains(respBody, `"code":"AI_CREDITS_EXHAUSTED"`) || !strings.Contains(respBody, `"creditsResetAt":"2027-01-01T00:00:00Z"`) {
		t.Fatalf("expected AI_CREDITS_EXHAUSTED with creditsResetAt in SSE failed frame, got: %s", respBody)
	}
}

func TestCapabilitiesReportWorkflowProviders(t *testing.T) {
	cfg := config.AIConfig{
		Enabled: true, NibEnabled: true, PlaygroundEnabled: true,
		Canvas: config.AIWorkflowConfig{Provider: config.AIProviderGroq},
	}
	svc := application.NewService(cfg, 10, stubGen{}, stubStore{}, stubLimiter{})
	rec := httptest.NewRecorder()
	NewHandler(svc).capabilities(rec, httptest.NewRequest(http.MethodGet, "/ai/capabilities", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `"aiProvider":"groq"`) || !strings.Contains(body, `"playgroundProvider":"openrouter"`) {
		t.Fatalf("unexpected provider capabilities: %s", body)
	}
}
