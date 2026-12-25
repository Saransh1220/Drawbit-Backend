package domain

import (
	"strings"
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
		NibAvailableNotes: []NibNoteMeta{
			{ID: "note-1", Title: "Idempotency Notes"},
			{ID: "note-1", Title: "Duplicate ignored"},
			{ID: "bad", Title: "<script>alert(1)</script>"},
		},
	}

	got, err := ValidateRequest(base)
	if err != nil {
		t.Fatalf("expected valid nib request, got error: %v", err)
	}
	if got.NibScope != NibScopeSelection || len(got.SelectedNodeIDs) != 1 {
		t.Fatalf("unexpected validated nib request: %+v", got)
	}
	if len(got.NibAvailableNotes) != 1 || got.NibAvailableNotes[0].Title != "Idempotency Notes" {
		t.Fatalf("expected sanitized single note meta, got %+v", got.NibAvailableNotes)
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

func TestCompleteNibToolTurn_AllCapabilitiesAndSafety(t *testing.T) {
	blankReq := GenerateRequest{
		RequestID:  "11111111-1111-4111-8111-111111111111",
		Mode:       ModeNib,
		Prompt:     "How does a video call work?",
		NibVersion: 1,
		NibScope:   NibScopeCanvas,
	}

	// 1. Plain conversational text without tools.
	plainRes, err := CompleteNibToolTurn(blankReq, "Idempotency ensures repeating a request has the same effect.", nil)
	if err != nil || plainRes.Answer == "" || len(plainRes.Ops) != 0 {
		t.Fatalf("expected plain conversational result, got %+v err=%v", plainRes, err)
	}

	// 2. create_diagram + create_note combined.
	diagRes, err := CompleteNibToolTurn(blankReq, "", []ToolCall{
		{
			ID:   "c1",
			Name: ToolCreateDiagram,
			Arguments: `{"title":"Payment flow","subtitle":"Green = success.","answer":"Drafted the flow.","nodes":[
				{"id":"p1","label":"Start","nodeKind":"terminal","tone":"success","lane":"main"},
				{"id":"p2","label":"Validate","nodeKind":"decision","tone":"neutral","lane":"main"}
			],"edges":[
				{"id":"e1","from":"p1","to":"p2","label":"Check","role":"primary"},
				{"id":"e2","from":"p2","to":"p99","label":"Dangling","role":"error"}
			]}`,
		},
		{
			ID:        "c2",
			Name:      ToolCreateNote,
			Arguments: `{"title":"Notes","markdown":"## Overview\nUse idempotency keys."}`,
		},
	})
	if err != nil || len(diagRes.Ops) != 4 || diagRes.Title != "Payment flow" || diagRes.SuggestedNote == nil {
		t.Fatalf("unexpected diagram+note result: %+v err=%v", diagRes, err)
	}

	// 3. create_mermaid_diagram accepted; conflicting create_diagram + create_mermaid_diagram rejected.
	mermaidRes, err := CompleteNibToolTurn(blankReq, "", []ToolCall{
		{ID: "c1", Name: ToolCreateMermaidDiagram, Arguments: `{"title":"Schema","subtitle":"","answer":"Drafted ER.","mermaid":"erDiagram\nUSER ||--o{ ORDER : places"}`},
	})
	if err != nil || !strings.HasPrefix(mermaidRes.Mermaid, "erDiagram\n") {
		t.Fatalf("expected mermaid result, got %+v err=%v", mermaidRes, err)
	}
	if _, err := CompleteNibToolTurn(blankReq, "", []ToolCall{
		{ID: "c1", Name: ToolCreateDiagram, Arguments: `{"title":"A","subtitle":"","answer":"","nodes":[{"id":"p1","label":"S","nodeKind":"terminal","tone":"success","lane":"main"}],"edges":[]}`},
		{ID: "c2", Name: ToolCreateMermaidDiagram, Arguments: `{"title":"B","subtitle":"","answer":"","mermaid":"erDiagram\nA ||--o{ B : links"}`},
	}); err == nil {
		t.Fatal("expected conflicting diagrams error")
	}

	// 4. Existing graph tools: explain_nodes, add_steps (echo skip + collision reject), recolor_shapes, rename_shapes, move_shapes.
	graphReq := GenerateRequest{
		Mode:  ModeNib,
		Nodes: []NodeInput{{ID: "n1", Label: "Auth valid?", Type: "diamond"}, {ID: "n2", Label: "Signaling", Type: "rectangle"}},
		Edges: []EdgeInput{{ID: "a1", FromID: "n1", ToID: "n2"}},
	}
	mixedRes, err := CompleteNibToolTurn(graphReq, "", []ToolCall{
		{ID: "c1", Name: ToolExplainNodes, Arguments: `{"answer":"Auth gates signaling.","focus":[{"target":"n1","reason":"Checks token.","markdown":"**JWT** verification."}]}`},
		{ID: "c2", Name: ToolAddSteps, Arguments: `{"answer":"Added rate limit.","nodes":[{"id":"n1","label":"Auth valid?","nodeKind":"decision","tone":"neutral","lane":"main"},{"id":"p1","label":"Rate limit","nodeKind":"step","tone":"neutral","lane":"above"}],"edges":[{"id":"e1","from":"p1","to":"n2","label":"allow","role":"primary"}],"rewires":[{"target":"a1","from":"n1","to":"p1"}]}`},
		{ID: "c3", Name: ToolRecolorShapes, Arguments: `{"answer":"Styled blue.","styles":[{"target":"n1","fillColor":"#1E3A5F","strokeColor":"#60a5fa","textColor":"#f8fafc"}]}`},
		{ID: "c4", Name: ToolRenameShapes, Arguments: `{"answer":"Renamed.","edits":[{"target":"n1","label":"Token valid?"}]}`},
		{ID: "c5", Name: ToolMoveShapes, Arguments: `{"answer":"Shifted.","moves":[{"target":"n2","near":"n1","direction":"down"}]}`},
	})
	if err != nil {
		t.Fatalf("expected combined existing-graph tools to succeed, got %v", err)
	}
	if len(mixedRes.Ops) != 6 {
		t.Fatalf("expected 6 ops (echoed n1 skipped), got %+v", mixedRes.Ops)
	}
	if mixedRes.Ops[3].Kind != "edit_style" || mixedRes.Ops[3].FillColor != "#1e3a5f" {
		t.Fatalf("expected normalized edit_style, got %+v", mixedRes.Ops[3])
	}

	// Colliding alias with different label still rejected.
	if _, err := CompleteNibToolTurn(graphReq, "", []ToolCall{
		{ID: "c1", Name: ToolAddSteps, Arguments: `{"answer":"","nodes":[{"id":"n1","label":"Rate limit","nodeKind":"step","tone":"neutral","lane":"main"}],"edges":[],"rewires":[]}`},
	}); err == nil || !strings.Contains(err.Error(), "duplicate or invalid node alias") {
		t.Fatalf("expected collision error, got %v", err)
	}

	// Invalid color, unsafe HTML, unknown tool, and clarification+mutation must fail.
	for _, calls := range [][]ToolCall{
		{{ID: "c1", Name: ToolRecolorShapes, Arguments: `{"answer":"","styles":[{"target":"n1","fillColor":"blue","strokeColor":"","textColor":""}]}`}},
		{{ID: "c1", Name: ToolExplainNodes, Arguments: `{"answer":"<script>x</script>","focus":[]}`}},
		{{ID: "c1", Name: "delete_database", Arguments: `{}`}},
		{
			{ID: "c1", Name: ToolRecolorShapes, Arguments: `{"answer":"","styles":[{"target":"n1","fillColor":"#112233","strokeColor":"","textColor":""}]}`},
			{ID: "c2", Name: ToolAskClarification, Arguments: `{"question":"Which color?","options":["Blue"]}`},
		},
		{{ID: "c1", Name: ToolCreateDiagram, Arguments: `{not-json`}},
	} {
		if _, err := CompleteNibToolTurn(graphReq, "", calls); err == nil {
			t.Fatalf("expected tool call batch to fail: %+v", calls)
		}
	}

	// 5. Standalone ask_clarification sanitizes unsafe options and preserves safe chips.
	clarifyRes, err := CompleteNibToolTurn(graphReq, "", []ToolCall{
		{ID: "c1", Name: ToolAskClarification, Arguments: `{"question":"Which nodes should I recolor?","options":["Selected nodes","Whole diagram","<script>bad</script>"]}`},
	})
	if err != nil || clarifyRes.Clarification == nil || len(clarifyRes.Clarification.Options) != 2 {
		t.Fatalf("unexpected clarification result: %+v err=%v", clarifyRes, err)
	}

	// 6. Empty answer & no tool calls rejected.
	if _, err := CompleteNibToolTurn(blankReq, "   ", nil); err == nil {
		t.Fatal("expected error for empty tool turn")
	}

	// 7. Semantic componentId hints stay independent of nodeKind and safely normalize invalid values.
	hintRes, err := CompleteNibToolTurn(blankReq, "", []ToolCall{
		{
			ID:   "c1",
			Name: ToolCreateDiagram,
			Arguments: `{"title":"API stack","subtitle":"","answer":"Drafted.","nodes":[
				{"id":"p1","label":"Session Cache","nodeKind":"step","tone":"neutral","lane":"below","componentId":"Redis-Cache"},
				{"id":"p2","label":"Cache hit?","nodeKind":"decision","tone":"neutral","lane":"main","componentId":"redis-cache@2"},
				{"id":"p3","label":"Bundle","nodeKind":"step","tone":"neutral","lane":"main","componentId":"bundle"},
				{"id":"p4","label":"Bad URL","nodeKind":"step","tone":"neutral","lane":"main","componentId":"https://evil.example/x.svg"},
				{"id":"p5","label":"Fallback node","nodeKind":"terminal","tone":"success","lane":"main","componentId":"mystery-widget"}
			],"edges":[]}`,
		},
	})
	if err != nil {
		t.Fatalf("expected componentId diagram turn to succeed, got %v", err)
	}
	if len(hintRes.Ops) != 5 {
		t.Fatalf("expected 5 node ops, got %d", len(hintRes.Ops))
	}
	if hintRes.Ops[0].ComponentID != "redis-cache" || hintRes.Ops[0].NodeKind != "step" {
		t.Fatalf("expected normalized redis-cache with step kind, got %+v", hintRes.Ops[0])
	}
	if hintRes.Ops[1].ComponentID != "" || hintRes.Ops[1].NodeKind != "decision" {
		t.Fatalf("expected pinned revision hint stripped while preserving decision kind, got %+v", hintRes.Ops[1])
	}
	if hintRes.Ops[2].ComponentID != "" || hintRes.Ops[3].ComponentID != "" {
		t.Fatalf("expected reserved/URL component hints cleared, got %+v %+v", hintRes.Ops[2], hintRes.Ops[3])
	}
	if hintRes.Ops[4].ComponentID != "mystery-widget" || hintRes.Ops[4].NodeKind != "terminal" {
		t.Fatalf("expected valid unknown slug preserved for client fallback, got %+v", hintRes.Ops[4])
	}
}
