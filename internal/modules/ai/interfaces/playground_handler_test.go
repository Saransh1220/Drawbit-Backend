package interfaces

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/application"
	auth "github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/go-chi/chi/v5"
)

func makeCapabilitiesRouter(nibEnabled, playgroundEnabled bool) http.Handler {
	cfg := config.AIConfig{
		Enabled:                 true,
		NibEnabled:              nibEnabled,
		PlaygroundEnabled:       playgroundEnabled,
		OpenRouterAPIKey:        "k",
		OpenRouterModel:         "openrouter/free",
		MaxOutputTokensDiagram:  1000,
		MaxOutputTokensSketch:   1000,
		MaxOutputTokensNodeDocs: 1000,
		RequestDeadline:         5 * time.Second,
		ProviderTimeout:         3 * time.Second,
	}
	svc := application.NewService(cfg, 10, stubGen{}, stubStore{}, stubLimiter{})
	h := NewHandler(svc)
	r := chi.NewRouter()
	h.RegisterRoutes(r, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), auth.ContextKeyUserID, "user-1")))
		})
	})
	return r
}

func TestCapabilitiesPlaygroundFlag(t *testing.T) {
	// Flag off: playgroundEnabled omitted (safe for older clients).
	rec := httptest.NewRecorder()
	makeCapabilitiesRouter(true, false).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ai/capabilities", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var payload struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if _, exists := payload.Data["playgroundEnabled"]; exists {
		t.Fatalf("expected playgroundEnabled omitted when false, got %v", payload.Data)
	}

	// Flag on + Nib on: playgroundEnabled is true.
	rec = httptest.NewRecorder()
	makeCapabilitiesRouter(true, true).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ai/capabilities", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	payload.Data = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if payload.Data["playgroundEnabled"] != true {
		t.Fatalf("expected playgroundEnabled=true, got %v", payload.Data)
	}

	// Flag on + Nib off: playgroundEnabled stays off.
	rec = httptest.NewRecorder()
	makeCapabilitiesRouter(false, true).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ai/capabilities", nil))
	payload.Data = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if _, exists := payload.Data["playgroundEnabled"]; exists {
		t.Fatalf("expected playgroundEnabled omitted when Nib disabled, got %v", payload.Data)
	}
}
