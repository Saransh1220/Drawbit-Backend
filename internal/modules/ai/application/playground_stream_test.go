package application

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/shared/config"
)

type fakePlaygroundGen struct {
	resp        domain.ProviderResponse
	err         error
	seenTools   []string
	seenRequest domain.ProviderRequest
}

func (f *fakePlaygroundGen) Generate(context.Context, domain.ProviderRequest) (domain.ProviderResponse, error) {
	return f.resp, f.err
}

func (f *fakePlaygroundGen) StreamTools(_ context.Context, req domain.ProviderRequest, emit func(domain.ProviderStreamEvent) error) (domain.ProviderResponse, error) {
	f.seenRequest = req
	f.seenTools = make([]string, 0, len(req.Tools))
	for _, t := range req.Tools {
		f.seenTools = append(f.seenTools, t.Name)
	}
	if emit != nil {
		_ = emit(domain.ProviderStreamEvent{Kind: "tool_start", ToolName: domain.ToolProposeCheckoutPlayground})
	}
	return f.resp, f.err
}

type fakePlaygroundStore struct {
	completed int
	failed    int
	lastFP    [32]byte
}

func (s *fakePlaygroundStore) Admit(_ context.Context, _ string, _ domain.GenerateRequest, fp [32]byte, monthly int, _ time.Time) (domain.AdmissionResult, error) {
	s.lastFP = fp
	return domain.AdmissionResult{
		Outcome:        domain.AdmissionGranted,
		AdmissionMonth: "2026-12",
		Credits:        domain.CreditState{Remaining: monthly, Limit: monthly},
	}, nil
}

func (s *fakePlaygroundStore) Complete(_ context.Context, _, _, _ string, monthly int, _ domain.GenerateResponse, _ time.Time) (domain.CreditState, error) {
	s.completed++
	return domain.CreditState{Remaining: monthly - 1, Limit: monthly}, nil
}

func (s *fakePlaygroundStore) Fail(_ context.Context, _, _, _ string, _ time.Time) error {
	s.failed++
	return nil
}

type fakePlaygroundLimiter struct{}

func (fakePlaygroundLimiter) Acquire(context.Context, string) (func(), time.Duration, error) {
	return func() {}, 0, nil
}

func playgroundTestConfig(enabled bool) config.AIConfig {
	return config.AIConfig{
		Enabled:                 true,
		NibEnabled:              true,
		PlaygroundEnabled:       enabled,
		OpenRouterAPIKey:        "test-key",
		OpenRouterModel:         "openrouter/free",
		MaxOutputTokensDiagram:  1024,
		MaxOutputTokensSketch:   1024,
		MaxOutputTokensNodeDocs: 2048,
		RequestDeadline:         5 * time.Second,
		ProviderTimeout:         3 * time.Second,
	}
}

func playgroundTestReq(intent string) domain.GenerateRequest {
	return domain.GenerateRequest{
		RequestID:  "550e8400-e29b-41d4-a716-446655440000",
		Mode:       domain.ModeNib,
		Prompt:     "Build me a tiny checkout system I can play with.",
		Theme:      domain.ThemeLight,
		NibVersion: domain.NibProtocolVersion,
		NibScope:   domain.NibScopeCanvas,
		NibIntent:  intent,
	}
}

func TestStreamPlaygroundCapabilityGateAndToolAllowlist(t *testing.T) {
	// Disabled when DRAWBIT_PLAYGROUND_ENABLED is false even if Nib is enabled.
	disabledSvc := NewService(playgroundTestConfig(false), 10, &fakePlaygroundGen{}, &fakePlaygroundStore{}, fakePlaygroundLimiter{})
	if disabledSvc.PlaygroundEnabled() {
		t.Fatalf("expected PlaygroundEnabled to be false")
	}
	if _, err := disabledSvc.Stream(context.Background(), "u-1", playgroundTestReq(domain.NibIntentPlayground), func(StreamUpdate) error { return nil }); err == nil {
		t.Fatalf("expected AI_DISABLED when playground flag is off")
	}

	// Enabled: exposes only propose_checkout_playground and ask_clarification and validates blueprint.
	gen := &fakePlaygroundGen{
		resp: domain.ProviderResponse{
			ToolCalls: []domain.ToolCall{
				{
					ID:        "tc-1",
					Name:      domain.ToolProposeCheckoutPlayground,
					Arguments: `{"title":"Checkout sandbox","answer":"Try sending a payment, taking the worker offline, and restoring it.","queueCapacity":5,"processingDelayMs":600,"retryDelayMs":2000,"maxAttempts":3}`,
				},
			},
		},
	}
	store := &fakePlaygroundStore{}
	svc := NewService(playgroundTestConfig(true), 10, gen, store, fakePlaygroundLimiter{})
	var statuses []string
	outcome, err := svc.Stream(context.Background(), "u-1", playgroundTestReq(domain.NibIntentPlayground), func(u StreamUpdate) error {
		if u.Event == "status" {
			statuses = append(statuses, u.Status)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("expected playground stream success, got %v", err)
	}
	if len(gen.seenTools) != 4 {
		t.Fatalf("expected 4 playground tools on blank canvas, got %v", gen.seenTools)
	}
	if gen.seenTools[0] != domain.ToolProposeCheckoutPlayground || gen.seenTools[1] != domain.ToolProposePlayground || gen.seenTools[2] != domain.ToolProposePlaygroundPatch || gen.seenTools[3] != domain.ToolAskClarification {
		t.Fatalf("unexpected tools exposed in playground mode: %v", gen.seenTools)
	}
	if outcome.Response.Nib == nil || outcome.Response.Nib.Playground == nil {
		t.Fatalf("expected validated playground blueprint in response")
	}
	if store.completed != 1 || store.failed != 0 {
		t.Fatalf("expected 1 completed debit and 0 failures, got completed=%d failed=%d", store.completed, store.failed)
	}
	if len(statuses) < 2 || statuses[len(statuses)-1] != "sketching" {
		t.Fatalf("expected sketching status update, got %v", statuses)
	}
	playgroundFP := store.lastFP

	// Compare fingerprint against edit intent.
	editGen := &fakePlaygroundGen{resp: domain.ProviderResponse{Content: "Plain answer."}}
	editStore := &fakePlaygroundStore{}
	editSvc := NewService(playgroundTestConfig(true), 10, editGen, editStore, fakePlaygroundLimiter{})
	if _, err := editSvc.Stream(context.Background(), "u-1", playgroundTestReq(domain.NibIntentEdit), func(StreamUpdate) error { return nil }); err != nil {
		t.Fatalf("edit stream failed: %v", err)
	}
	if playgroundFP == editStore.lastFP {
		t.Fatalf("expected playground and edit requests to have distinct idempotency fingerprints")
	}
}

func TestStreamPlaygroundRejectsInvalidOrTruncatedOutputWithoutDebit(t *testing.T) {
	// Invalid tool call fails without debit.
	badGen := &fakePlaygroundGen{
		resp: domain.ProviderResponse{
			ToolCalls: []domain.ToolCall{
				{ID: "tc-bad", Name: domain.ToolCreateDiagram, Arguments: `{}`},
			},
		},
	}
	badStore := &fakePlaygroundStore{}
	svc := NewService(playgroundTestConfig(true), 10, badGen, badStore, fakePlaygroundLimiter{})
	if _, err := svc.Stream(context.Background(), "u-1", playgroundTestReq(domain.NibIntentPlayground), func(StreamUpdate) error { return nil }); err == nil {
		t.Fatalf("expected error for disallowed tool call")
	}
	if badStore.completed != 0 || badStore.failed != 1 {
		t.Fatalf("expected no debit and 1 fail cleanup, got completed=%d failed=%d", badStore.completed, badStore.failed)
	}

	// Truncated / failed provider stream fails without debit.
	truncGen := &fakePlaygroundGen{err: errors.New("unexpected EOF")}
	truncStore := &fakePlaygroundStore{}
	truncSvc := NewService(playgroundTestConfig(true), 10, truncGen, truncStore, fakePlaygroundLimiter{})
	if _, err := truncSvc.Stream(context.Background(), "u-1", playgroundTestReq(domain.NibIntentPlayground), func(StreamUpdate) error { return nil }); err == nil {
		t.Fatalf("expected error for truncated stream")
	}
	if truncStore.completed != 0 || truncStore.failed != 1 {
		t.Fatalf("expected no debit and 1 fail cleanup on truncation, got completed=%d failed=%d", truncStore.completed, truncStore.failed)
	}
}

func TestStreamPlaygroundPatchSessionRestrictsToolsToPatchAndClarification(t *testing.T) {
	req := domain.GenerateRequest{
		RequestID:       "550e8400-e29b-41d4-a716-446655440001",
		Mode:            domain.ModeNib,
		Prompt:          "Add Auth Service and connect it\n\nPlayground scenario snapshot (revision 2):\n{\"rev\":2,\"nodes\":[{\"id\":\"n1\",\"label\":\"Start\",\"profileRef\":\"workload_source@1\"}]}",
		Theme:           domain.ThemeDark,
		NibVersion:      domain.NibProtocolVersion,
		NibScope:        domain.NibScopeCanvas,
		NibIntent:       domain.NibIntentPlayground,
		Nodes:           []domain.NodeInput{{ID: "n1", Label: "Start", Type: "rectangle"}},
		SelectedNodeIDs: []string{"n1"},
	}
	gen := &fakePlaygroundGen{
		resp: domain.ProviderResponse{
			ToolCalls: []domain.ToolCall{
				{
					ID:        "tc-patch",
					Name:      domain.ToolProposePlaygroundPatch,
					Arguments: `{"answer":"Adding Auth Service and wiring it in.","baseRevision":2,"reason":"Add auth","operations":[{"op":"add_node","targetNodeId":"auth","label":"Auth Service","profileRef":"server@1"}]}`,
				},
			},
		},
	}
	store := &fakePlaygroundStore{}
	svc := NewService(playgroundTestConfig(true), 10, gen, store, fakePlaygroundLimiter{})
	outcome, err := svc.Stream(context.Background(), "u-1", req, func(StreamUpdate) error { return nil })
	if err != nil {
		t.Fatalf("expected patch session stream success, got %v", err)
	}
	if len(gen.seenTools) != 2 || gen.seenTools[0] != domain.ToolProposePlaygroundPatch || gen.seenTools[1] != domain.ToolAskClarification {
		t.Fatalf("expected patch session to expose only [propose_playground_patch, ask_clarification], got %v", gen.seenTools)
	}
	if outcome.Response.Nib == nil || outcome.Response.Nib.PlaygroundPatch == nil {
		t.Fatalf("expected validated playground patch in response")
	}
	sysPrompt := buildNibSystemPrompt(req, nil)
	if !strings.Contains(sysPrompt, "cache@1(in → hit, miss, error") ||
		!strings.Contains(sysPrompt, "decision@1(in → true, false") ||
		!strings.Contains(sysPrompt, "requestClass[default|read|write|payment|upload]") ||
		!strings.Contains(sysPrompt, "Wire cache-aside forward only") {
		t.Fatalf("expected patch system prompt to document cache@1/decision@1 ports, cache-aside rule, and requestClass enums, got %q", sysPrompt)
	}
}

func TestStreamTypedPlaygroundEdit(t *testing.T) {
	revision := 3
	req := playgroundTestReq(domain.NibIntentPlayground)
	req.Prompt = "Add a worker."
	req.PlaygroundEdit = &domain.PlaygroundEditContext{
		Revision: &revision,
		Nodes:    []domain.PlaygroundComponentDef{{ID: "job-queue", Label: "Queue", ProfileRef: "queue@1"}},
	}
	for _, tc := range []struct {
		name      string
		tool      domain.ToolCall
		wantError bool
	}{
		{"valid patch", domain.ToolCall{Name: domain.ToolProposePlaygroundPatch, Arguments: `{"baseRevision":3,"answer":"Add a worker.","reason":"Process jobs","operations":[{"op":"add_node","targetNodeId":"worker","label":"Worker","profileRef":"worker@1"}]}`}, false},
		{"wrong revision", domain.ToolCall{Name: domain.ToolProposePlaygroundPatch, Arguments: `{"baseRevision":2,"answer":"Add a worker.","reason":"Process jobs","operations":[{"op":"add_node","targetNodeId":"worker","label":"Worker","profileRef":"worker@1"}]}`}, true},
		{"missing revision", domain.ToolCall{Name: domain.ToolProposePlaygroundPatch, Arguments: `{"answer":"Add a worker.","reason":"Process jobs","operations":[{"op":"add_node","targetNodeId":"worker","label":"Worker","profileRef":"worker@1"}]}`}, true},
		{"unoffered tool", domain.ToolCall{Name: domain.ToolProposeCheckoutPlayground, Arguments: `{"title":"Checkout","answer":"Try the simulation","queueCapacity":50,"workerProcessingDelayMs":100,"retryDelayMs":300,"maxAttempts":3}`}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gen := &fakePlaygroundGen{resp: domain.ProviderResponse{ToolCalls: []domain.ToolCall{tc.tool}}}
			store := &fakePlaygroundStore{}
			cfg := playgroundTestConfig(true)
			cfg.Playground = config.AIWorkflowConfig{Provider: config.AIProviderGroq, Model: "playground-model", MaxTokens: 1700}
			svc := NewService(cfg, 10, gen, store, fakePlaygroundLimiter{})
			result, err := svc.Stream(t.Context(), "user", req, func(StreamUpdate) error { return nil })
			if got := strings.Join(gen.seenTools, ","); got != "propose_playground_patch,ask_clarification" {
				t.Fatalf("tools = %s", got)
			}
			if gen.seenRequest.Provider != config.AIProviderGroq || gen.seenRequest.Model != "playground-model" || gen.seenRequest.MaxTokens != 1700 {
				t.Fatalf("unexpected Playground routing: %s %s %d", gen.seenRequest.Provider, gen.seenRequest.Model, gen.seenRequest.MaxTokens)
			}
			if !strings.Contains(gen.seenRequest.UserPrompt, `"playgroundEdit":{"revision":3`) || !strings.Contains(gen.seenRequest.UserPrompt, `"prompt":"Add a worker."`) {
				t.Fatalf("structured edit missing: %s", gen.seenRequest.UserPrompt)
			}
			if tc.wantError {
				if err == nil || store.completed != 0 || store.failed != 1 {
					t.Fatalf("expected a failed turn with no debit: %v, %+v", err, store)
				}
				return
			}
			if err != nil || store.completed != 1 || result.Response.Nib == nil || result.Response.Nib.PlaygroundPatch == nil {
				t.Fatalf("expected completed patch: %+v, %v", result, err)
			}
		})
	}
}
