package application

import (
	"github.com/drawbit/backend/internal/modules/ai/domain"
	"testing"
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
