package application

import "testing"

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
