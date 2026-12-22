package application

import (
	"context"
	"strings"
	"testing"

	"github.com/drawbit/backend/internal/modules/ai/domain"
)

func TestDiagramFlowPreviewsCompleteLabeledNodes(t *testing.T) {
	content := `{"n":[{"t":"User","k":"terminal"},{"t":"Valid input?",`
	flow := parseFlow(content)
	if len(flow.Nodes) != 1 || flow.Nodes[0].Label != "User" {
		t.Fatalf("incomplete preview: %+v", flow)
	}
}

func TestDiagramFlowValidatesLabelsAndEndpoints(t *testing.T) {
	good := `{"e":[{"a":1,"b":2,"t":"Yes"}],"n":[{"t":"Valid input?","k":"decision"},{"t":"Create account","k":"step"}]}`
	flow, err := completeFlow(good)
	if err != nil || len(flow.Nodes) != 2 || len(flow.Edges) != 1 {
		t.Fatalf("expected a complete, labeled flow: %+v %v", flow, err)
	}
	for _, bad := range []string{
		`{"n":[{"t":"","k":"step"}],"e":[]}`,
		`{"n":[{"t":"Account","k":"step"}],"e":[{"a":1,"b":2,"t":""}]}`,
		`{"n":[{"t":"Account","k":"step"},{"t":"Login","k":"step"}],"e":[]}`,
		`{"n":[{"t":"<img>","k":"step"}],"e":[]}`,
	} {
		if _, err := completeFlow(bad); err == nil {
			t.Fatalf("accepted invalid diagram %s", bad)
		}
	}
}

type flowStreamFunc func(context.Context, domain.ProviderRequest, func(string) error) (domain.ProviderResponse, error)

func (f flowStreamFunc) Stream(ctx context.Context, req domain.ProviderRequest, emit func(string) error) (domain.ProviderResponse, error) {
	return f(ctx, req, emit)
}

func TestDiagramStreamUsesConfiguredOutputBudget(t *testing.T) {
	const budget = 2048
	provider := flowStreamFunc(func(_ context.Context, req domain.ProviderRequest, _ func(string) error) (domain.ProviderResponse, error) {
		if req.MaxTokens != budget {
			t.Fatalf("provider received %d output tokens, want %d", req.MaxTokens, budget)
		}
		return domain.ProviderResponse{}, nil
	})
	if _, err := streamFlow(t.Context(), provider, domain.ProviderRequest{MaxTokens: budget}, domain.GenerateRequest{}, func(StreamUpdate) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestDiagramStreamUsesExpansionPromptWhenNodesSelected(t *testing.T) {
	var seenPrompt string
	provider := flowStreamFunc(func(_ context.Context, req domain.ProviderRequest, _ func(string) error) (domain.ProviderResponse, error) {
		seenPrompt = req.SystemPrompt
		return domain.ProviderResponse{}, nil
	})
	input := domain.GenerateRequest{Mode: domain.ModeDiagram, SelectedNodeIDs: []string{"object-1", "object-2"}}
	if _, err := streamFlow(t.Context(), provider, domain.ProviderRequest{MaxTokens: 1024}, input, func(StreamUpdate) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(seenPrompt, "Do NOT redraw or repeat the whole diagram") {
		t.Fatalf("expected expansion prompt, got: %s", seenPrompt)
	}
}
