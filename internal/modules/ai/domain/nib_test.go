package domain

import (
	"testing"
)

func TestValidateRequest_Nib(t *testing.T) {
	base := GenerateRequest{
		RequestID:  "11111111-1111-4111-8111-111111111111",
		Mode:       ModeNib,
		Prompt:     "Explain what happens if this callback fires twice.",
		NibVersion: 1,
		NibScope:   NibScopeSelection,
		SelectedNodeIDs: []string{
			"n1",
		},
		Nodes: []NodeInput{
			{ID: "n1", Label: "Payment Webhook", Type: "rectangle"},
			{ID: "n2", Label: "Charge Order", Type: "rectangle"},
		},
		Edges: []EdgeInput{
			{FromID: "n1", ToID: "n2", Label: "POST"},
		},
	}

	got, err := ValidateRequest(base)
	if err != nil {
		t.Fatalf("expected valid nib request, got error: %v", err)
	}
	if got.NibScope != NibScopeSelection || len(got.SelectedNodeIDs) != 1 {
		t.Fatalf("unexpected validated nib request: %+v", got)
	}

	// Reject Nib-only fields on legacy modes.
	legacy := base
	legacy.Mode = ModeDiagram
	if _, err := ValidateRequest(legacy); err == nil {
		t.Fatal("expected error when Nib-only fields are sent in diagram mode")
	}

	// Reject invalid version.
	badVer := base
	badVer.NibVersion = 2
	if _, err := ValidateRequest(badVer); err == nil {
		t.Fatal("expected error for unsupported nibVersion")
	}

	// Reject selection scope with empty selection.
	emptySel := base
	emptySel.SelectedNodeIDs = nil
	if _, err := ValidateRequest(emptySel); err == nil {
		t.Fatal("expected error for selection scope with no selectedNodeIds")
	}

	// Allow canvas scope with empty board.
	emptyCanvas := GenerateRequest{
		RequestID:  "11111111-1111-4111-8111-111111111111",
		Mode:       ModeNib,
		Prompt:     "Draw a simple checkout flow.",
		NibVersion: 1,
		NibScope:   NibScopeCanvas,
	}
	if _, err := ValidateRequest(emptyCanvas); err != nil {
		t.Fatalf("expected empty canvas scope to be valid, got: %v", err)
	}
}

func TestCompleteNibResult_Validation(t *testing.T) {
	req := GenerateRequest{
		RequestID: "11111111-1111-4111-8111-111111111111",
		Mode:      ModeNib,
		Prompt:    "Demonstrate an idempotency check.",
		Nodes: []NodeInput{
			{ID: "n1", Label: "Webhook", Type: "rectangle"},
			{ID: "n2", Label: "Charge", Type: "rectangle"},
		},
	}

	valid := `{
		"steps": [
			{"kind":"focus","target":"n1","reason":"Callback entry"},
			{"kind":"explain","text":"A duplicate callback could trigger the charge step twice.","refs":["n1","n2"]},
			{"kind":"node","id":"p1","label":"Idempotency Check","nodeKind":"decision"},
			{"kind":"edge","id":"e1","from":"n1","to":"p1","label":"Key"},
			{"kind":"edit_label","target":"n2","label":"Charge Once"},
			{"kind":"note","title":"Idempotency","markdown":"## Overview\nStore provider event IDs."}
		],
		"coverage": "Reviewed 2 nodes and 0 edges."
	}`
	res, err := CompleteNibResult(req, valid)
	if err != nil {
		t.Fatalf("expected valid result, got %v", err)
	}
	if len(res.Ops) != 4 || res.SuggestedNote == nil || res.Answer == "" {
		t.Fatalf("unexpected nib result: %+v", res)
	}

	// Unknown target must fail.
	badTarget := `{"steps":[{"kind":"focus","target":"unknown"}]}`
	if _, err := CompleteNibResult(req, badTarget); err == nil {
		t.Fatal("expected error for unknown focus target")
	}

	// Unsafe HTML must fail.
	unsafe := `{"steps":[{"kind":"explain","text":"<script>alert(1)</script>"}]}`
	if _, err := CompleteNibResult(req, unsafe); err == nil {
		t.Fatal("expected error for unsafe HTML in explanation")
	}

	// Edit targeting non-existent node must fail.
	badEdit := `{"steps":[{"kind":"node","id":"p1","label":"New","nodeKind":"step"},{"kind":"edit_label","target":"p1","label":"Nope"}]}`
	if _, err := CompleteNibResult(req, badEdit); err == nil {
		t.Fatal("expected error when edit_label targets a proposed rather than existing node")
	}

	// Typed top-level wire payload with alphabetically ordered keys (answer, edges, nodes) on blank canvas.
	blankReq := GenerateRequest{
		RequestID:  "11111111-1111-4111-8111-111111111111",
		Mode:       ModeNib,
		Prompt:     "sketch payment flow",
		NibVersion: 1,
		NibScope:   NibScopeCanvas,
	}
	typedBlank := `{"answer":"Start leads to validation and outcome.","edges":[{"id":"e1","from":"p1","to":"p2","label":"Check"}],"nodes":[{"id":"p1","label":"Start","nodeKind":"terminal"},{"id":"p2","label":"Validate","nodeKind":"decision"}]}`
	blankRes, err := CompleteNibResult(blankReq, typedBlank)
	if err != nil {
		t.Fatalf("expected valid typed blank-canvas result, got %v", err)
	}
	if len(blankRes.Ops) != 3 || blankRes.Answer == "" {
		t.Fatalf("unexpected blank-canvas nib result: %+v", blankRes)
	}
}

func TestNibIntentAndCanvasCommands(t *testing.T) {
	req := GenerateRequest{
		Mode: ModeNib, NibIntent: NibIntentEdit,
		Nodes: []NodeInput{{ID: "n1", Type: "rectangle"}, {ID: "n2", Type: "diamond"}},
		Edges: []EdgeInput{{ID: "a1", FromID: "n1", ToID: "n2"}},
	}
	payload := `{"answer":"Reroute the payment check.","moves":[{"target":"n2","near":"n1","direction":"down"}],"rewires":[{"target":"a1","from":"n1","to":""}]}`
	result, err := CompleteNibResult(req, payload)
	if err != nil || len(result.Ops) != 2 || result.Ops[0].Direction != "down" || result.Ops[1].To != "" {
		t.Fatalf("unexpected edit response: %+v %v", result, err)
	}
	req.NibIntent = NibIntentExplain
	result, err = CompleteNibResult(req, payload)
	if err != nil || len(result.Ops) != 0 {
		t.Fatalf("explanation exposed edit operations: %+v %v", result, err)
	}
	req.NibIntent = NibIntentEdit
	for _, bad := range []string{
		`{"rewires":[{"target":"bad","from":"n1","to":"n2"}]}`,
		`{"rewires":[{"target":"a1","from":"n1","to":"bad"}]}`,
		`{"moves":[{"target":"n1","near":"n2","direction":"arbitrary"}]}`,
	} {
		if _, err := CompleteNibResult(req, bad); err == nil {
			t.Fatalf("accepted invalid edit: %s", bad)
		}
	}
}

func TestNibFocusMarkdownForExistingAndProposedNodes(t *testing.T) {
	req := GenerateRequest{
		Mode: ModeNib, NibIntent: NibIntentEdit,
		Nodes: []NodeInput{{ID: "n1", Type: "rectangle"}},
	}
	raw := `{"answer":"Add a retry check.","nodes":[{"id":"p1","label":"Check retry","nodeKind":"decision"}],"focus":[{"target":"n1","reason":"Validate input.","markdown":"**Validate** required fields."},{"target":"p1","reason":"Check the previous attempt.","markdown":"- Read the prior result."}]}`
	result, err := CompleteNibResult(req, raw)
	if err != nil || len(result.Steps) != 4 {
		t.Fatalf("unexpected response: %+v %v", result, err)
	}
	if result.Steps[1].Markdown != "**Validate** required fields." || result.Steps[2].Markdown != "- Read the prior result." {
		t.Fatalf("missing per-node Markdown: %+v", result.Steps)
	}
	req.NibIntent = NibIntentExplain
	unsafe := `{"answer":"Validate first.","focus":[{"target":"n1","reason":"Validate input.","markdown":"<script>alert(1)</script>"}]}`
	result, err = CompleteNibResult(req, unsafe)
	if err != nil || result.Steps[0].Markdown != "" {
		t.Fatalf("unsafe Markdown should be dropped: %+v %v", result, err)
	}
}
