package application

import (
	"context"
	"strings"
	"testing"

	"github.com/drawbit/backend/internal/modules/ai/domain"
)

func TestSketchPreviewRequiresCompleteValidatedShapes(t *testing.T) {
	prefix := `{"answer":"","sketch":{"elements":[{"type":"rectangle","x1":0,"y1":0,"x2":100,"y2":50},`
	if got := readSketchPreview(prefix + `{"type":"ellipse"`); len(got) != 1 || got[0].Type != "rectangle" {
		t.Fatalf("preview = %+v", got)
	}
	if got := readSketchPreview(prefix + `{"type":"image","x1":0,"y1":0,"x2":100,"y2":50}`); len(got) != 1 {
		t.Fatalf("unsupported element entered preview: %+v", got)
	}
}

func TestFinalLabelEditsAreScoped(t *testing.T) {
	req := domain.GenerateRequest{SelectedNodeIDs: []string{"one"}}
	good := `{"edits":[{"nodeId":"one","label":"Revised"}]}`
	if edits, err := completeLabelEdits(req, good); err != nil || len(edits) != 1 {
		t.Fatalf("edits=%+v error=%v", edits, err)
	}
	for _, bad := range []string{
		`{"edits":[{"nodeId":"other","label":"Revised"}]}`,
		`{"edits":[{"nodeId":"one","label":"<img>"}]}`,
		`{"edits":[{"nodeId":"one","label":"Revised","x":50}]}`,
	} {
		if _, err := completeLabelEdits(req, bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

type fakeTextStreamer struct {
	chunks []string
	last   domain.ProviderRequest
}

func (f *fakeTextStreamer) Stream(_ context.Context, req domain.ProviderRequest, emit func(string) error) (domain.ProviderResponse, error) {
	f.last = req
	for _, chunk := range f.chunks {
		if err := emit(chunk); err != nil {
			return domain.ProviderResponse{}, err
		}
	}
	return domain.ProviderResponse{Content: strings.Join(f.chunks, ""), FinishReason: "stop"}, nil
}

func TestDetailedNoteStreamAllowsMarkdownUpToLimit(t *testing.T) {
	longMarkdown := "## Overview\n\n" + strings.Repeat("Circuit breaker isolates downstream failures. ", 120)
	if len(longMarkdown) <= domain.MaxAnswerBytes || len(longMarkdown) > domain.MaxMarkdownBytes {
		t.Fatalf("fixture size %d out of expected range", len(longMarkdown))
	}
	streamer := &fakeTextStreamer{chunks: []string{longMarkdown[:2000], longMarkdown[2000:]}}
	var streamed strings.Builder
	req := domain.GenerateRequest{Mode: domain.ModeNodeDocs, DetailedNote: true, SelectedNodeIDs: []string{"object-1"}}
	_, err := streamProvider(context.Background(), streamer, domain.ProviderRequest{Mode: domain.ModeNodeDocs}, req, func(u StreamUpdate) error {
		streamed.WriteString(u.Text)
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !streamer.last.PlainText || !strings.Contains(streamer.last.SystemPrompt, "Markdown note") {
		t.Fatalf("expected plain-text Markdown prompt, got %+v", streamer.last)
	}
	if streamed.String() != longMarkdown {
		t.Fatalf("streamed length %d != %d", streamed.Len(), len(longMarkdown))
	}
}

func TestExplainStreamUsesDiagramContextAndGeneralKnowledge(t *testing.T) {
	streamer := &fakeTextStreamer{chunks: []string{"The gateway can notify the backend.", " The diagram shows their connection."}}
	req := domain.GenerateRequest{Mode: domain.ModeNodeDocs, SelectedNodeIDs: []string{"gateway"}}
	var updates []string

	_, err := streamProvider(context.Background(), streamer, domain.ProviderRequest{Mode: domain.ModeNodeDocs}, req, func(update StreamUpdate) error {
		updates = append(updates, update.Text)
		return nil
	})
	if err != nil {
		t.Fatalf("stream Explain response: %v", err)
	}
	if !streamer.last.PlainText || !strings.Contains(streamer.last.SystemPrompt, "your general engineering knowledge") ||
		!strings.Contains(streamer.last.SystemPrompt, "Never fabricate specifics") {
		t.Fatalf("unexpected Explain provider request: %+v", streamer.last)
	}
	if len(updates) != 2 || strings.Join(updates, "") != strings.Join(streamer.chunks, "") {
		t.Fatalf("unexpected Explain updates: %q", updates)
	}
}
