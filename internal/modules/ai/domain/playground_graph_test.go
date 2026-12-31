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

	// Full-control patch ops + previously missing params (quotaPerSecond, errorRate, readReplicas).
	fullPatch, err := CompleteNibToolTurn(req, "", []ToolCall{
		{
			ID:   "tc-p-full",
			Name: ToolProposePlaygroundPatch,
			Arguments: `{
				"answer":"Added cache, scaled server/worker/db, adjusted window and seed.",
				"baseRevision":3,
				"operations":[
					{"op":"add_node","targetNodeId":"c1","label":"Redis Cache","profileRef":"cache@1","componentRef":"redis-cache","params":{"capacity":200,"ttlMs":5000}},
					{"op":"add_edge","targetEdgeId":"e9","fromNodeId":"api","fromPort":"out","toNodeId":"c1","toPort":"in","label":"lookup","delayMs":5,"weight":1},
					{"op":"set_edge_param","targetEdgeId":"e9","delayMs":10,"weight":2},
					{"op":"set_param","targetNodeId":"api","profileRef":"server@1","paramKey":"quotaPerSecond","paramValue":25},
					{"op":"set_param","targetNodeId":"w","profileRef":"worker@1","paramKey":"errorRate","paramValue":0.15},
					{"op":"set_param","targetNodeId":"db","profileRef":"database@1","paramKey":"readReplicas","paramValue":2},
					{"op":"set_param","targetNodeId":"db","profileRef":"database@1","paramKey":"rateQuotaPerSec","paramValue":50},
					{"op":"set_param","targetNodeId":"db","profileRef":"database@1","paramKey":"readDuringPrimaryOutage","paramValue":"serve_stale"},
					{"op":"set_window","warmupMs":0,"measurementMs":10000,"drainMs":4000},
					{"op":"set_seed","seed":99},
					{"op":"set_title","label":"Cached Pipeline"},
					{"op":"remove_edge","targetEdgeId":"e_old"},
					{"op":"remove_node","targetNodeId":"n_old"}
				],
				"reason":"Full control test"
			}`,
		},
	})
	if err != nil {
		t.Fatalf("expected full playground patch success, got %v", err)
	}
	if fullPatch.PlaygroundPatch == nil || len(fullPatch.PlaygroundPatch.Operations) != 13 {
		t.Fatalf("unexpected full playgroundPatch: %+v", fullPatch.PlaygroundPatch)
	}

	// Reject out-of-range set_edge_param delayMs and bad add_node profile.
	if _, err := CompleteNibToolTurn(req, "", []ToolCall{
		{
			ID:        "tc-p-bad",
			Name:      ToolProposePlaygroundPatch,
			Arguments: `{"answer":"x","baseRevision":1,"operations":[{"op":"add_node","targetNodeId":"x","label":"Bad","profileRef":"hacker@1"}],"reason":"x"}`,
		},
	}); err == nil {
		t.Fatalf("expected unsupported add_node profileRef to be rejected")
	}

	// Normalize ASCII arrows in prose patch reasons while keeping HTML/script tags rejected.
	arrowRes, err := CompleteNibToolTurn(req, "", []ToolCall{
		{
			ID:        "tc-p-arrow",
			Name:      ToolProposePlaygroundPatch,
			Arguments: `{"answer":"Connecting auth.","baseRevision":1,"operations":[{"op":"set_seed","seed":7}],"reason":"Connect Start -> Auth Service -> API Gateway"}`,
		},
	})
	if err != nil || arrowRes.PlaygroundPatch == nil || arrowRes.PlaygroundPatch.Reason != "Connect Start → Auth Service → API Gateway" {
		t.Fatalf("expected normalized arrow patch reason, got res=%+v err=%v", arrowRes.PlaygroundPatch, err)
	}
	if _, err := CompleteNibToolTurn(req, "", []ToolCall{
		{
			ID:        "tc-p-xss",
			Name:      ToolProposePlaygroundPatch,
			Arguments: `{"answer":"bad","baseRevision":1,"operations":[{"op":"set_seed","seed":7}],"reason":"<script>alert(1)</script>"}`,
		},
	}); err == nil {
		t.Fatalf("expected HTML/script patch reason to be rejected")
	}

	// Larger full-flow patches (>24, <=MaxPlaygroundOps) are allowed; >MaxPlaygroundOps is rejected.
	revision := 1
	ops30 := make([]PlaygroundPatchOp, 30)
	for i := range ops30 {
		seed := i + 1
		ops30[i] = PlaygroundPatchOp{Op: "set_seed", Seed: &seed}
	}
	if _, err := validatePlaygroundPatch(ProposePlaygroundPatchArgs{BaseRevision: &revision, Operations: ops30}); err != nil {
		t.Fatalf("expected 30-op patch to pass, got %v", err)
	}
	opsOver := make([]PlaygroundPatchOp, MaxPlaygroundOps+1)
	for i := range opsOver {
		seed := i + 1
		opsOver[i] = PlaygroundPatchOp{Op: "set_seed", Seed: &seed}
	}
	if _, err := validatePlaygroundPatch(ProposePlaygroundPatchArgs{BaseRevision: &revision, Operations: opsOver}); err == nil {
		t.Fatalf("expected %d-op patch to be rejected", MaxPlaygroundOps+1)
	}

	// Realistic CDN cache ttlMs (>1h) and negative/too-low values clamp safely and persist back onto ops.
	clampRes, err := CompleteNibToolTurn(req, "", []ToolCall{
		{
			ID:   "tc-p-clamp",
			Name: ToolProposePlaygroundPatch,
			Arguments: `{
				"answer":"Added CDN edge cache.",
				"baseRevision":1,
				"operations":[
					{"op":"add_node","targetNodeId":"cdn","label":"CDN Edge","profileRef":"cache@1","params":{"capacity":500,"ttlMs":86400000}},
					{"op":"set_param","targetNodeId":"cdn","profileRef":"cache@1","paramKey":"ttlMs","paramValue":604800000},
					{"op":"set_param","targetNodeId":"cdn","paramKey":"ttlMs","paramValue":-50}
				],
				"reason":"Add CDN cache layer"
			}`,
		},
	})
	if err != nil {
		t.Fatalf("expected oversized ttlMs to clamp cleanly, got %v", err)
	}
	ops := clampRes.PlaygroundPatch.Operations
	if got := ops[0].Params["ttlMs"]; got != float64(3_600_000) {
		t.Fatalf("expected add_node ttlMs clamped to 3600000, got %#v", got)
	}
	if got := ops[1].ParamValue; got != float64(3_600_000) {
		t.Fatalf("expected set_param (with profileRef) ttlMs clamped to 3600000, got %#v", got)
	}
	if got := ops[2].ParamValue; got != float64(100) {
		t.Fatalf("expected set_param (without profileRef) ttlMs clamped to 100, got %#v", got)
	}
}
