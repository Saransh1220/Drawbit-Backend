package application

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/shared/config"
)

type fakeGen func(context.Context, domain.ProviderRequest) (domain.ProviderResponse, error)

func (f fakeGen) Generate(ctx context.Context, req domain.ProviderRequest) (domain.ProviderResponse, error) {
	return f(ctx, req)
}

type fakeStore struct {
	admitFn    func(context.Context, string, domain.GenerateRequest, [32]byte, int, time.Time) (domain.AdmissionResult, error)
	completeFn func(context.Context, string, string, string, int, domain.GenerateResponse, time.Time) (domain.CreditState, error)
	failedCode string
	failCount  int
}

func (s *fakeStore) Admit(ctx context.Context, u string, r domain.GenerateRequest, fp [32]byte, m int, now time.Time) (domain.AdmissionResult, error) {
	if s.admitFn != nil {
		return s.admitFn(ctx, u, r, fp, m, now)
	}
	return domain.AdmissionResult{Outcome: domain.AdmissionGranted, AdmissionMonth: "2026-12", Credits: domain.CreditState{Remaining: 5, Limit: 10}}, nil
}

func (s *fakeStore) Complete(ctx context.Context, u, id, mo string, m int, resp domain.GenerateResponse, now time.Time) (domain.CreditState, error) {
	if s.completeFn != nil {
		return s.completeFn(ctx, u, id, mo, m, resp, now)
	}
	return domain.CreditState{Remaining: 4, Limit: 10}, nil
}

func (s *fakeStore) Fail(_ context.Context, _, _, code string, _ time.Time) error {
	s.failedCode = code
	s.failCount++
	return nil
}

type fakeLimiter struct {
	err        error
	retryAfter time.Duration
	released   bool
	calls      int
}

func (l *fakeLimiter) Acquire(context.Context, string) (func(), time.Duration, error) {
	l.calls++
	if l.err != nil {
		return nil, l.retryAfter, l.err
	}
	return func() { l.released = true }, 0, nil
}

func testAICfg() config.AIConfig {
	return config.AIConfig{
		Enabled:                 true,
		OpenRouterAPIKey:        "k",
		OpenRouterModel:         "openrouter/free",
		MaxOutputTokensDiagram:  1600,
		MaxOutputTokensSketch:   2048,
		MaxOutputTokensNodeDocs: 2048,
		RequestDeadline:         5 * time.Second,
		ProviderTimeout:         3 * time.Second,
	}
}

func TestServiceDisabledAndReplay(t *testing.T) {
	svc := NewService(config.AIConfig{Enabled: false}, 10, nil, nil, nil)
	if _, err := svc.Generate(t.Context(), "u1", domain.GenerateRequest{}); err == nil || !strings.Contains(err.Error(), domain.CodeDisabled) {
		t.Fatalf("expected AI_DISABLED, got %v", err)
	}

	genCalled := false
	store := &fakeStore{
		admitFn: func(context.Context, string, domain.GenerateRequest, [32]byte, int, time.Time) (domain.AdmissionResult, error) {
			return domain.AdmissionResult{
				Outcome:        domain.AdmissionReplay,
				Credits:        domain.CreditState{Remaining: 2, Limit: 10},
				ReplayResponse: &domain.GenerateResponse{RequestID: "550e8400-e29b-41d4-a716-446655440000", Mermaid: "flowchart LR\nA-->B"},
			}, nil
		},
	}
	limiter := &fakeLimiter{}
	svc = NewService(testAICfg(), 10, fakeGen(func(context.Context, domain.ProviderRequest) (domain.ProviderResponse, error) {
		genCalled = true
		return domain.ProviderResponse{}, nil
	}), store, limiter)
	out, err := svc.Generate(t.Context(), "u1", domain.GenerateRequest{
		RequestID: "550e8400-e29b-41d4-a716-446655440000", Mode: domain.ModeDiagram, Prompt: "secret prompt text",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if genCalled || limiter.calls != 0 || !out.Replay || out.Response.CreditsRemaining != 2 {
		t.Fatalf("unexpected replay behavior: gen=%v calls=%d out=%+v", genCalled, limiter.calls, out)
	}
}

func TestServiceCleansUpAndRedactsLogs(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	store := &fakeStore{}
	limiter := &fakeLimiter{}
	svc := NewService(testAICfg(), 10, fakeGen(func(context.Context, domain.ProviderRequest) (domain.ProviderResponse, error) {
		return domain.ProviderResponse{Content: `{"mermaid":"flowchart LR\nA[<script>evil</script>]-->B"}`}, nil
	}), store, limiter, WithLogger(logger))

	_, err := svc.Generate(t.Context(), "u1", domain.GenerateRequest{
		RequestID: "550e8400-e29b-41d4-a716-446655440000", Mode: domain.ModeDiagram, Prompt: "MY_PRIVATE_PROMPT_123",
	})
	if err == nil || !strings.Contains(err.Error(), domain.CodeProviderInvalid) {
		t.Fatalf("expected invalid output error, got %v", err)
	}
	if store.failCount != 1 || !limiter.released {
		t.Fatalf("expected pending cleanup and limiter release: fail=%d released=%v", store.failCount, limiter.released)
	}
	if strings.Contains(logs.String(), "MY_PRIVATE_PROMPT_123") || strings.Contains(logs.String(), "evil") {
		t.Fatalf("logs leaked prompt or generated content: %s", logs.String())
	}

	// Limiter denial releases pending row immediately without calling provider.
	store2 := &fakeStore{}
	limiter2 := &fakeLimiter{err: domain.ErrRateLimited(domain.CodeRateLimited, "slow down"), retryAfter: 12 * time.Second}
	svc2 := NewService(testAICfg(), 10, fakeGen(func(context.Context, domain.ProviderRequest) (domain.ProviderResponse, error) {
		t.Fatal("provider must not be called when rate limited")
		return domain.ProviderResponse{}, errors.New("unreachable")
	}), store2, limiter2)
	out, err := svc2.Generate(t.Context(), "u1", domain.GenerateRequest{
		RequestID: "550e8400-e29b-41d4-a716-446655440001", Mode: domain.ModeDiagram, Prompt: "hello",
	})
	if err == nil || out.RetryAfter != 12*time.Second || store2.failCount != 1 {
		t.Fatalf("unexpected rate limit outcome: err=%v retry=%v fail=%d", err, out.RetryAfter, store2.failCount)
	}
}

func TestMaxTokensForMode_NibReasoningHeadroom(t *testing.T) {
	cfg := testAICfg()
	cfg.MaxOutputTokensNodeDocs = 3072
	svc := NewService(cfg, 10, nil, nil, nil)
	if got := svc.generationWorkflow(domain.GenerateRequest{Mode: domain.ModeNib}).MaxTokens; got != 3072 {
		t.Fatalf("reasoning disabled: got %d, want 3072", got)
	}
	if got := svc.generationWorkflow(domain.GenerateRequest{Mode: domain.ModeNodeDocs}).MaxTokens; got != 3072 {
		t.Fatalf("node_docs reasoning disabled: got %d, want 3072", got)
	}

	cfg.ReasoningEnabled = true
	svc = NewService(cfg, 10, nil, nil, nil)
	if got := svc.generationWorkflow(domain.GenerateRequest{Mode: domain.ModeNib}).MaxTokens; got != 8192 {
		t.Fatalf("reasoning enabled: got %d, want 8192", got)
	}
	if got := svc.generationWorkflow(domain.GenerateRequest{Mode: domain.ModeNodeDocs}).MaxTokens; got != 3072 {
		t.Fatalf("node_docs should stay unchanged: got %d, want 3072", got)
	}

	cfg.MaxOutputTokensNodeDocs = 12288
	svc = NewService(cfg, 10, nil, nil, nil)
	if got := svc.generationWorkflow(domain.GenerateRequest{Mode: domain.ModeNib}).MaxTokens; got != 12288 {
		t.Fatalf("explicit higher limit should be preserved: got %d, want 12288", got)
	}

	cfg.Provider = config.AIProviderGroq
	cfg.MaxOutputTokensNodeDocs = 3072
	cfg.ReasoningEnabled = true
	svc = NewService(cfg, 10, nil, nil, nil)
	if got := svc.generationWorkflow(domain.GenerateRequest{Mode: domain.ModeNib}).MaxTokens; got != 4096 {
		t.Fatalf("groq nib should stay capped at 4096 floor even with OPENROUTER_REASONING_ENABLED=true: got %d", got)
	}
	if got := svc.ProviderName(); got != "" {
		t.Fatalf("disabled service ProviderName() = %q, want empty", got)
	}
	enabledSvc := NewService(cfg, 10, fakeGen(nil), &fakeStore{}, &fakeLimiter{})
	if got := enabledSvc.ProviderName(); got != config.AIProviderGroq {
		t.Fatalf("ProviderName() = %q, want %q", got, config.AIProviderGroq)
	}
}
