package application

import (
	"context"
	"strings"
	"testing"

	"github.com/drawbit/backend/internal/modules/ai/domain"
)

type fakeNibStreamer struct {
	chunks []string
}

func (f fakeNibStreamer) Stream(_ context.Context, _ domain.ProviderRequest, emit func(string) error) (domain.ProviderResponse, error) {
	var all strings.Builder
	for _, chunk := range f.chunks {
		all.WriteString(chunk)
		if err := emit(chunk); err != nil {
			return domain.ProviderResponse{}, err
		}
	}
	return domain.ProviderResponse{Content: all.String(), FinishReason: "stop"}, nil
}

func TestStreamNib_EmitsEarlyStepsBeforeCompletion(t *testing.T) {
	input := domain.GenerateRequest{
		RequestID:  "11111111-1111-4111-8111-111111111111",
		Mode:       domain.ModeNib,
		Prompt:     "What happens on a duplicate callback?",
		NibVersion: 1,
		NibScope:   domain.NibScopeSelection,
		SelectedNodeIDs: []string{
			"n1",
		},
		Nodes: []domain.NodeInput{
			{ID: "n1", Label: "Webhook", Type: "rectangle"},
			{ID: "n2", Label: "Charge", Type: "rectangle"},
		},
	}

	streamer := fakeNibStreamer{
		chunks: []string{
			`{"answer":"A retry can call Charge twice.",`,
			`"edges":[{"id":"e1","from":"n1","to":"p1","label":"Check"}],`,
			`"edits":[],`,
			`"focus":[{"target":"n1","reason":"Entry"}],`,
			`"nodes":[{"id":"p1","label":"Idempotency Check","nodeKind":"decision"}]}`,
		},
	}

	var events []string
	_, err := streamNib(context.Background(), streamer, domain.ProviderRequest{Mode: domain.ModeNib}, input, func(u StreamUpdate) error {
		events = append(events, u.Event)
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected stream error: %v", err)
	}

	joined := strings.Join(events, ",")
	for _, expected := range []string{"status", "focus", "explanation", "preview"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("expected event %q in %q", expected, joined)
		}
	}
	input.NibIntent = domain.NibIntentExplain
	events = nil
	_, err = streamNib(context.Background(), streamer, domain.ProviderRequest{Mode: domain.ModeNib}, input, func(u StreamUpdate) error {
		events = append(events, u.Event)
		return nil
	})
	if err != nil || strings.Contains(strings.Join(events, ","), "preview") {
		t.Fatalf("explanation streamed unexpected edits: %v %v", events, err)
	}
}
