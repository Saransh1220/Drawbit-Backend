package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/shared/config"
)

func TestOpenRouterClientSuccessAndCompatibilityModes(t *testing.T) {
	var seenAuth string
	var seenBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenBody = nil
		if err := json.NewDecoder(r.Body).Decode(&seenBody); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"{\"mermaid\":\"flowchart LR\\nA-->B\",\"markdown\":\"\",\"answer\":\"Done\"}"}}]}`))
	}))
	defer server.Close()

	client := NewOpenRouterClient(config.AIConfig{
		OpenRouterAPIKey:   "sk-test-secret",
		OpenRouterModel:    "openrouter/free",
		OpenRouterJSONMode: config.AIJSONModeSchema,
	}, WithEndpoint(server.URL))

	resp, err := client.Generate(t.Context(), domain.ProviderRequest{
		Mode:         domain.ModeDiagram,
		SystemPrompt: "sys",
		UserPrompt:   "usr",
		MaxTokens:    800,
		SchemaName:   "drawbit_diagram_v1",
		JSONSchema:   map[string]any{"type": "object"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if seenAuth != "Bearer sk-test-secret" {
		t.Fatalf("unexpected auth header: %q", seenAuth)
	}
	if seenBody["model"] != "openrouter/free" || seenBody["stream"] != false {
		t.Fatalf("unexpected payload: %+v", seenBody)
	}
	if seenBody["provider"] == nil {
		t.Fatal("expected provider.require_parameters in json_schema mode")
	}
	if seenBody["reasoning"] == nil {
		t.Fatal("expected reasoning disabled payload by default")
	}
	if !strings.Contains(resp.Content, "flowchart LR") {
		t.Fatalf("unexpected content: %q", resp.Content)
	}

	compat := NewOpenRouterClient(config.AIConfig{
		OpenRouterAPIKey:   "sk-test-secret",
		OpenRouterModel:    "openrouter/free",
		OpenRouterJSONMode: config.AIJSONModeObject,
		ReasoningEnabled:   true,
	}, WithEndpoint(server.URL))
	if _, err := compat.Generate(t.Context(), domain.ProviderRequest{
		Mode: domain.ModeDiagram, SystemPrompt: "s", UserPrompt: "u", MaxTokens: 500, SchemaName: "x", JSONSchema: map[string]any{},
	}); err != nil {
		t.Fatalf("json_object compatibility mode failed: %v", err)
	}
	if seenBody["provider"] != nil {
		t.Fatal("did not expect provider.require_parameters in json_object mode")
	}
	if seenBody["reasoning"] != nil {
		t.Fatal("did not expect reasoning override when ReasoningEnabled is true")
	}
}

func TestOpenRouterClientErrorMappingAndBounds(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		headers   map[string]string
		body      string
		wantCode  string
		wantRetry time.Duration
	}{
		{
			name:      "429 bounded retry-after",
			status:    http.StatusTooManyRequests,
			headers:   map[string]string{"Retry-After": "99999"},
			body:      `{"error":{"message":"secret upstream detail"}}`,
			wantCode:  domain.CodeProviderQuota,
			wantRetry: time.Duration(domain.MaxRetryAfterSeconds) * time.Second,
		},
		{
			name:     "500 sanitized",
			status:   http.StatusInternalServerError,
			body:     `sensitive internal provider stack trace`,
			wantCode: domain.CodeProviderError,
		},
		{
			name:     "200 embedded error",
			status:   http.StatusOK,
			body:     `{"error":{"code":502,"message":"upstream failed"}}`,
			wantCode: domain.CodeProviderError,
		},
		{
			name:     "empty choices",
			status:   http.StatusOK,
			body:     `{"choices":[]}`,
			wantCode: domain.CodeProviderInvalid,
		},
		{
			name:     "refusal",
			status:   http.StatusOK,
			body:     `{"choices":[{"finish_reason":"stop","message":{"refusal":"Cannot do that"}}]}`,
			wantCode: domain.CodeProviderInvalid,
		},
		{
			name:     "truncated output",
			status:   http.StatusOK,
			body:     `{"choices":[{"finish_reason":"length","message":{"content":"{\"mermaid\":\"flow"}}]}`,
			wantCode: domain.CodeProviderInvalid,
		},
		{
			name:     "oversized body",
			status:   http.StatusOK,
			body:     `{"choices":[{"message":{"content":"` + strings.Repeat("x", domain.MaxProviderBodyBytes+10) + `"}}]}`,
			wantCode: domain.CodeProviderInvalid,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := NewOpenRouterClient(config.AIConfig{OpenRouterAPIKey: "k", OpenRouterModel: "m"}, WithEndpoint(srv.URL))
			_, err := c.Generate(t.Context(), domain.ProviderRequest{Mode: domain.ModeDiagram, MaxTokens: 100})
			var pErr *domain.ProviderError
			if !errors.As(err, &pErr) {
				t.Fatalf("expected ProviderError, got %T (%v)", err, err)
			}
			if !strings.Contains(pErr.Error(), tc.wantCode) {
				t.Fatalf("got error %q, want code %s", pErr.Error(), tc.wantCode)
			}
			if strings.Contains(pErr.Error(), "sensitive") || strings.Contains(pErr.Error(), "secret upstream") {
				t.Fatalf("raw provider body leaked into error: %s", pErr.Error())
			}
			if tc.wantRetry > 0 && pErr.RetryAfter != tc.wantRetry {
				t.Fatalf("got retryAfter %v, want %v", pErr.RetryAfter, tc.wantRetry)
			}
		})
	}
}

func TestOpenRouterClientBlocksRedirectsAndHonorsCancel(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("client must not follow redirects")
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirector.Close()

	c := NewOpenRouterClient(config.AIConfig{OpenRouterAPIKey: "k", OpenRouterModel: "m"}, WithEndpoint(redirector.URL))
	if _, err := c.Generate(t.Context(), domain.ProviderRequest{Mode: domain.ModeDiagram, MaxTokens: 100}); err == nil {
		t.Fatal("expected redirect to fail")
	}

	ctx, cancel := context.WithCancel(t.Context())
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		time.Sleep(50 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer slow.Close()
	cSlow := NewOpenRouterClient(config.AIConfig{OpenRouterAPIKey: "k", OpenRouterModel: "m"}, WithEndpoint(slow.URL))
	if _, err := cSlow.Generate(ctx, domain.ProviderRequest{Mode: domain.ModeDiagram, MaxTokens: 100}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
