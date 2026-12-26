package domain

import (
	"encoding/json"
	"os"
	"testing"
)

type graphFixtureFile struct {
	Version int `json:"version"`
	Valid   []struct {
		Name     string                  `json:"name"`
		Scenario PlaygroundScenarioGraph `json:"scenario"`
	} `json:"valid"`
	Invalid []struct {
		Name     string                  `json:"name"`
		Scenario PlaygroundScenarioGraph `json:"scenario"`
	} `json:"invalid"`
}

func TestValidatePlaygroundGraphSharedFixtures(t *testing.T) {
	raw, err := os.ReadFile("testdata/graph_scenarios.json")
	if err != nil {
		t.Fatalf("read shared graph fixtures: %v", err)
	}
	var fixtures graphFixtureFile
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatalf("decode graph fixtures: %v", err)
	}
	for _, tc := range fixtures.Valid {
		t.Run("valid/"+tc.Name, func(t *testing.T) {
			if _, err := ValidatePlaygroundScenarioGraph(tc.Scenario); err != nil {
				t.Fatalf("expected valid graph, got %v", err)
			}
		})
	}
	for _, tc := range fixtures.Invalid {
		t.Run("invalid/"+tc.Name, func(t *testing.T) {
			if _, err := ValidatePlaygroundScenarioGraph(tc.Scenario); err == nil {
				t.Fatalf("expected invalid graph %q to fail", tc.Name)
			}
		})
	}
}

func TestPlaygroundM3ToolsValidation(t *testing.T) {
	req, err := ValidateRequest(GenerateRequest{
		RequestID:  "550e8400-e29b-41d4-a716-446655440000",
		Mode:       ModeNib,
		Prompt:     "Map these nodes or build an upload pipeline.",
		NibVersion: NibProtocolVersion,
		NibScope:   NibScopeCanvas,
		NibIntent:  NibIntentPlayground,
		Nodes:      []NodeInput{{ID: "n1", Label: "Redis", Type: "icon"}},
		Edges:      []EdgeInput{{ID: "a1", FromID: "n1", ToID: "n1"}},
	})
	if err != nil {
		t.Fatalf("validate request: %v", err)
	}

	// Valid propose_playground.
	res, err := CompleteNibToolTurn(req, "", []ToolCall{
		{
			ID:   "tc-g1",
			Name: ToolProposePlayground,
			Arguments: `{
				"id":"upload-flow",
				"title":"Upload flow",
				"answer":"Draft upload pipeline ready.",
				"nodes":[
					{"id":"c","label":"Client","profileRef":"workload_source@1","componentRef":"web-client"},
					{"id":"w","label":"Worker","profileRef":"worker@1","params":{"replicas":2}}
				],
				"edges":[{"id":"e1","from":{"nodeId":"c","port":"out"},"to":{"nodeId":"w","port":"in"}}],
				"faults":[],
				"assumptions":["Single worker queue assumed"]
			}`,
		},
	})
	if err != nil {
		t.Fatalf("expected propose_playground success, got %v", err)
	}
	if res.PlaygroundGraph == nil || len(res.PlaygroundGraph.Scenario.Nodes) != 2 {
		t.Fatalf("unexpected playgroundGraph: %+v", res.PlaygroundGraph)
	}

	// Valid map_playground_selection.
	mapRes, err := CompleteNibToolTurn(req, "", []ToolCall{
		{
			ID:   "tc-m1",
			Name: ToolMapPlaygroundSelection,
			Arguments: `{
				"answer":"Confirm Redis role.",
				"nodes":[{"alias":"n1","status":"needs_input","choices":["cache@1","queue@1"],"reason":"Redis can be cache or queue."}],
				"edges":[{"alias":"a1","status":"needs_input","reason":"Confirm target."}],
				"assumptions":[]
			}`,
		},
	})
	if err != nil {
		t.Fatalf("expected map_playground_selection success, got %v", err)
	}
	if mapRes.PlaygroundMapping == nil || len(mapRes.PlaygroundMapping.Nodes) != 1 {
		t.Fatalf("unexpected playgroundMapping: %+v", mapRes.PlaygroundMapping)
	}

	// Reject unknown alias in map_playground_selection.
	if _, err := CompleteNibToolTurn(req, "", []ToolCall{
		{
			ID:        "tc-m-bad",
			Name:      ToolMapPlaygroundSelection,
			Arguments: `{"answer":"x","nodes":[{"alias":"n99","status":"playable","profileRef":"server@1"}],"edges":[],"assumptions":[]}`,
		},
	}); err == nil {
		t.Fatalf("expected unknown alias to be rejected")
	}

	// Valid propose_playground_patch.
	patchRes, err := CompleteNibToolTurn(req, "", []ToolCall{
		{
			ID:   "tc-p1",
			Name: ToolProposePlaygroundPatch,
			Arguments: `{
				"answer":"Scaling worker to 3 replicas.",
				"baseRevision":2,
				"operations":[{"op":"set_param","targetNodeId":"w","profileRef":"worker@1","paramKey":"replicas","paramValue":3}],
				"reason":"Reduce upload backlog"
			}`,
		},
	})
	if err != nil {
		t.Fatalf("expected propose_playground_patch success, got %v", err)
	}
	if patchRes.PlaygroundPatch == nil || patchRes.PlaygroundPatch.BaseRevision != 2 {
		t.Fatalf("unexpected playgroundPatch: %+v", patchRes.PlaygroundPatch)
	}
}
