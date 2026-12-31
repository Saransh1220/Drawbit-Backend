package application

import (
	"testing"

	"github.com/drawbit/backend/internal/modules/interview/domain"
)

func TestReadToolHelpersCoverEvidenceHistoryAndRubricProjection(t *testing.T) {
	cat := testCatalog(t)
	q, _ := cat.GetLatestPublished("webhook-delivery")
	graph := domain.BoardGraph{
		Nodes: []domain.ProjectedNode{{Alias: "n1", ElementID: "el-1", Type: "rectangle", Label: "API"}},
		Edges: []domain.ProjectedEdge{{Alias: "e1", ElementID: "el-2", FromAlias: "n1", ToAlias: "n2", Label: "send"}},
	}
	cps := []domain.Checkpoint{
		{ID: "cp-1", Stage: domain.StageBriefClarify, StageRevision: 1, SummaryText: "Initial"},
		{ID: "cp-2", Stage: domain.StageInterfacesData, StageRevision: 1, SummaryText: "API"},
		{ID: "cp-3", Stage: domain.StageHighLevelDesign, StageRevision: 1, SummaryText: "HLD"},
		{ID: "cp-4", Stage: domain.StageDeepDive, StageRevision: 1, SummaryText: "Deep dive"},
	}

	ev := resolveBoardEvidence(graph, cps, `{"refs":["n1","e1"]}`)
	if len(ev["nodes"].([]map[string]any)) != 1 || len(ev["edges"].([]map[string]any)) != 1 {
		t.Fatalf("unexpected board evidence: %+v", ev)
	}

	hist := resolveRecentCheckpoints(cps, `{"limit":3}`)
	if hist["omitted"].(int) != 1 || len(hist["checkpoints"].([]map[string]any)) != 3 {
		t.Fatalf("expected 3 checkpoints with 1 omitted, got %+v", hist)
	}

	// Coaching slice must omit full grading anchors.
	coachSlice := resolveRubricSlice(q, domain.StageHighLevelDesign, false, `{}`)
	coachItems := coachSlice["criteria"].([]map[string]any)
	if len(coachItems) == 0 || coachItems[0]["anchors"] != nil {
		t.Fatalf("coaching rubric slice must omit grading anchors: %+v", coachItems)
	}

	// Debrief slice includes anchors across all dimensions.
	fullSlice := resolveRubricSlice(q, domain.StageWrapDebrief, true, `{}`)
	if len(fullSlice["criteria"].([]map[string]any)) != len(q.Rubric) {
		t.Fatalf("expected full rubric slice for debrief")
	}

	if got := truncate("abcdef", 3); got != "abc" {
		t.Fatalf("expected truncated string abc, got %q", got)
	}
	if statusForTool(toolReadBoardEvidence) != "reading_board" || statusForTool(toolReadRecentCheckpoints) != "reading_history" || statusForTool(toolGetRubricSlice) != "checking_rubric" {
		t.Fatal("unexpected statusForTool mappings")
	}
}

func assertStrictObjectSchema(t *testing.T, name string, schema map[string]any) {
	t.Helper()
	if schema["type"] != "object" {
		return
	}
	if schema["additionalProperties"] != false {
		t.Fatalf("schema %s must set additionalProperties=false", name)
	}
	props, _ := schema["properties"].(map[string]any)
	reqList, _ := schema["required"].([]string)
	reqSet := make(map[string]bool, len(reqList))
	for _, r := range reqList {
		reqSet[r] = true
	}
	for k, v := range props {
		if !reqSet[k] {
			t.Fatalf("schema %s property %q must be listed in required for strict tool calling", name, k)
		}
		if sub, ok := v.(map[string]any); ok {
			assertStrictObjectSchema(t, name+"."+k, sub)
			if items, ok := sub["items"].(map[string]any); ok {
				assertStrictObjectSchema(t, name+"."+k+"[]", items)
			}
		}
	}
}

func TestAllInterviewToolSchemasAreStrictCompatible(t *testing.T) {
	for _, td := range readToolDefs(domain.TurnDebrief) {
		assertStrictObjectSchema(t, td.Name, td.Parameters)
	}
	assertStrictObjectSchema(t, submitInterviewerToolDef().Name, submitInterviewerToolDef().Parameters)
	assertStrictObjectSchema(t, submitDebriefToolDef().Name, submitDebriefToolDef().Parameters)
}
