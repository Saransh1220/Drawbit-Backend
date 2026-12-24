package domain

import (
	"math"
	"strings"
	"testing"
)

func TestValidateRequestModesAndBounds(t *testing.T) {
	validUUID := "550e8400-e29b-41d4-a716-446655440000"

	t.Run("diagram valid", func(t *testing.T) {
		req, err := ValidateRequest(GenerateRequest{
			RequestID: validUUID,
			Mode:      ModeDiagram,
			Prompt:    "  Order processing flow  ",
			Theme:     ThemeLight,
			Context:   &ContextSummary{ElementCount: 4, NotesCount: 1},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.Prompt != "Order processing flow" || req.Theme != ThemeLight {
			t.Fatalf("unexpected normalized req: %+v", req)
		}
	})

	t.Run("bad uuid and mode", func(t *testing.T) {
		if _, err := ValidateRequest(GenerateRequest{RequestID: "not-a-uuid", Mode: ModeDiagram, Prompt: "hi"}); err == nil {
			t.Fatal("expected invalid uuid error")
		}
		if _, err := ValidateRequest(GenerateRequest{RequestID: validUUID, Mode: Mode("unknown"), Prompt: "hi"}); err == nil {
			t.Fatal("expected invalid mode error")
		}
	})

	t.Run("prompt bounds", func(t *testing.T) {
		tooLong := strings.Repeat("a", MaxPromptRunes+1)
		if _, err := ValidateRequest(GenerateRequest{RequestID: validUUID, Mode: ModeDiagram, Prompt: tooLong}); err == nil {
			t.Fatal("expected prompt length error")
		}
		if _, err := ValidateRequest(GenerateRequest{RequestID: validUUID, Mode: ModeSketch, Prompt: "   "}); err == nil {
			t.Fatal("expected empty prompt error")
		}
	})

	t.Run("node_docs validation", func(t *testing.T) {
		base := GenerateRequest{
			RequestID:       validUUID,
			Mode:            ModeNodeDocs,
			SelectedNodeIDs: []string{"n1"},
			Nodes: []NodeInput{
				{ID: "n1", Label: "API Gateway", Type: "rectangle"},
				{ID: "n2", Label: "Orders DB", Type: "cylinder"},
			},
			Edges: []EdgeInput{{FromID: "n1", ToID: "n2", Label: "queries"}},
		}
		got, err := ValidateRequest(base)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Prompt == "" {
			t.Fatal("expected default prompt for node_docs")
		}
		missingRef := base
		missingRef.SelectedNodeIDs = []string{"missing"}
		if _, err := ValidateRequest(missingRef); err == nil {
			t.Fatal("expected error for missing selected node")
		}
		badEdge := base
		badEdge.Edges = []EdgeInput{{FromID: "n1", ToID: "ghost"}}
		if _, err := ValidateRequest(badEdge); err == nil {
			t.Fatal("expected error for dangling edge reference")
		}
	})

	t.Run("canonical fingerprint distinguishes input", func(t *testing.T) {
		r1, _ := ValidateRequest(GenerateRequest{RequestID: validUUID, Mode: ModeDiagram, Prompt: "Auth flow"})
		r2, _ := ValidateRequest(GenerateRequest{RequestID: validUUID, Mode: ModeDiagram, Prompt: "Auth flow", Theme: ThemeDark})
		r3, _ := ValidateRequest(GenerateRequest{RequestID: validUUID, Mode: ModeDiagram, Prompt: "Billing flow"})
		if r1.Fingerprint() != r2.Fingerprint() {
			t.Fatal("default theme should match explicit dark theme fingerprint")
		}
		if r1.Fingerprint() == r3.Fingerprint() {
			t.Fatal("different prompts must produce different fingerprints")
		}
	})
}

func TestValidateMermaidRejectsUnsafeContent(t *testing.T) {
	valid := "flowchart LR\nA[Client] --> B[API]\nB --> C[(DB)]"
	if _, err := ValidateMermaid(valid); err != nil {
		t.Fatalf("expected valid mermaid: %v", err)
	}
	seq := "sequenceDiagram\nparticipant U as User\nparticipant A as API\nU->>A: Login"
	if _, err := ValidateMermaid(seq); err != nil {
		t.Fatalf("expected valid sequence diagram: %v", err)
	}
	for _, sample := range []string{
		"erDiagram\nUSER ||--o{ ORDER : places\nUSER {\n  uuid id PK\n  string email\n}",
		"classDiagram\nclass Order {\n  +string id\n  +submit()\n}",
		"stateDiagram-v2\n[*] --> Draft\nDraft --> Submitted",
	} {
		if _, err := ValidateMermaid(sample); err != nil {
			t.Fatalf("expected valid mermaid sample %q: %v", sample, err)
		}
	}
	escapedAndSemicolon := `flowchart lr;\nA[Client] --> B[Webhook]`
	got, err := ValidateMermaid(escapedAndSemicolon)
	if err != nil || !strings.HasPrefix(got, "flowchart lr\n") {
		t.Fatalf("expected normalized mermaid header and newlines, got %q err=%v", got, err)
	}

	hostile := []string{
		"",
		"pie title Bad\n\"A\": 1",
		"```mermaid\nflowchart LR\nA-->B\n```",
		"flowchart LR\n%%{init: {'theme': 'base'}}%%\nA-->B",
		"flowchart LR\nA-->B\nclick A \"https://evil.test\"",
		"flowchart LR\nA[<script>alert(1)</script>]-->B",
		"flowchart LR\nA[Visit https://evil.test]-->B",
		"flowchart LR\nA-->B\nstyle A fill:url(https://x.test)",
		"flowchart LR\nA[ok]-->B\nhref A \"javascript:alert(1)\"",
	}
	for _, src := range hostile {
		if _, err := ValidateMermaid(src); err == nil {
			t.Fatalf("expected hostile mermaid to be rejected: %q", src)
		}
	}
}

func TestValidateSketchAndMarkdownSafety(t *testing.T) {
	validSketch := `{"answer":"Simple card.","sketch":{"elements":[{"type":"rectangle","x1":-100,"y1":-60,"x2":100,"y2":60,"strokeColor":"#302d36","strokeWidth":2,"strokeStyle":"solid","strokeOpacity":1,"backgroundColor":"transparent","fillStyle":"sketch","fillOpacity":0.2,"roughness":1.1}]}}`
	req := GenerateRequest{RequestID: "550e8400-e29b-41d4-a716-446655440000", Mode: ModeSketch, Prompt: "card"}
	res, err := ValidateAndBuildResponse(req, validSketch)
	if err != nil || res.Sketch == nil || len(res.Sketch.Elements) != 1 {
		t.Fatalf("expected valid sketch, got %+v err=%v", res, err)
	}

	if _, err := ValidateSketch([]SketchElement{{Type: "iframe", X1: 0, Y1: 0, X2: 10, Y2: 10}}); err == nil {
		t.Fatal("expected unsupported sketch element type error")
	}
	if _, err := ValidateSketch([]SketchElement{{Type: "rectangle", X1: math.NaN(), Y1: 0, X2: 10, Y2: 10}}); err == nil {
		t.Fatal("expected NaN coordinate error")
	}
	if _, err := ValidateSketch([]SketchElement{{Type: "rectangle", X1: 0, Y1: 0, X2: MaxSketchCoord + 1, Y2: 10}}); err == nil {
		t.Fatal("expected out-of-range coordinate error")
	}
	tooMany := make([]SketchElement, MaxSketchElements+1)
	for i := range tooMany {
		tooMany[i] = SketchElement{Type: "rectangle", X1: 0, Y1: 0, X2: 10, Y2: 10}
	}
	if _, err := ValidateSketch(tooMany); err == nil {
		t.Fatal("expected element count cap error")
	}

	hostileMD := []string{
		"<script>alert(1)</script>",
		"<img src=x onerror=alert(1)>",
		"[click](javascript:alert(1))",
		"![tracker](https://evil.test/pixel.png)",
	}
	for _, md := range hostileMD {
		if _, err := ValidateMarkdown(md); err == nil {
			t.Fatalf("expected hostile markdown to be rejected: %q", md)
		}
	}
	if _, err := ValidateMarkdown("## API Gateway\n- Validates JWT tokens."); err != nil {
		t.Fatalf("expected safe markdown to pass: %v", err)
	}
}

func TestValidateNodeDocsOutputChecksOwnership(t *testing.T) {
	req := GenerateRequest{
		RequestID:       "550e8400-e29b-41d4-a716-446655440000",
		Mode:            ModeNodeDocs,
		SelectedNodeIDs: []string{"n1"},
	}
	if _, err := ValidateAndBuildResponse(req, `{"nodeDocs":[{"nodeId":"other","markdown":"## Hi"}]}`); err == nil {
		t.Fatal("expected unexpected nodeId rejection")
	}
	if _, err := ValidateAndBuildResponse(req, `{"nodeDocs":[{"nodeId":"n1","markdown":"## A"},{"nodeId":"n1","markdown":"## B"}]}`); err == nil {
		t.Fatal("expected duplicate nodeId rejection")
	}
	res, err := ValidateAndBuildResponse(req, `{"nodeDocs":[{"nodeId":"n1","markdown":"## Gateway\nRoutes traffic."}]}`)
	if err != nil || len(res.NodeDocs) != 1 || res.NodeDocs[0].NodeID != "n1" {
		t.Fatalf("expected valid node docs, got %+v err=%v", res, err)
	}
}
