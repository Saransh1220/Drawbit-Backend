package domain

import "testing"

func TestPlaygroundEditValidationAndFingerprint(t *testing.T) {
	createRequest := func() GenerateRequest {
		revision := 0
		return GenerateRequest{
			RequestID: "550e8400-e29b-41d4-a716-446655440000",
			Mode:      ModeNib, NibVersion: NibProtocolVersion, NibScope: NibScopeCanvas, NibIntent: NibIntentPlayground,
			Prompt: "Edit the simulation",
			PlaygroundEdit: &PlaygroundEditContext{
				Revision: &revision, SelectedNodeID: "cache",
				Nodes: []PlaygroundComponentDef{{ID: "cache", Label: "Cache", ProfileRef: "cache@1"}},
			},
		}
	}

	request := createRequest()
	if _, err := ValidateRequest(request); err != nil {
		t.Fatal(err)
	}
	other := createRequest()
	*other.PlaygroundEdit.Revision = 1
	if request.Fingerprint() == other.Fingerprint() {
		t.Fatal("edit revision has to affect request identity")
	}
	other = createRequest()
	other.PlaygroundEdit.Nodes[0].Label = "L1 cache"
	if request.Fingerprint() == other.Fingerprint() {
		t.Fatal("edit snapshot has to affect request identity")
	}

	for _, tc := range []struct {
		name   string
		change func(*GenerateRequest)
	}{
		{"missing revision", func(req *GenerateRequest) { req.PlaygroundEdit.Revision = nil }},
		{"wrong intent", func(req *GenerateRequest) { req.NibIntent = NibIntentEdit }},
		{"ambiguous graph", func(req *GenerateRequest) { req.Nodes = []NodeInput{{ID: "another"}} }},
		{"unknown selection", func(req *GenerateRequest) { req.PlaygroundEdit.SelectedNodeID = "missing" }},
		{"invalid edge", func(req *GenerateRequest) {
			req.PlaygroundEdit.Edges = []PlaygroundEdgeDef{{
				ID: "link", From: PlaygroundEdgeEndpoint{NodeID: "cache", Port: "hit"}, To: PlaygroundEdgeEndpoint{NodeID: "missing", Port: "in"},
			}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := createRequest()
			tc.change(&req)
			if _, err := ValidateRequest(req); err == nil {
				t.Fatal("expected invalid request")
			}
		})
	}
}
