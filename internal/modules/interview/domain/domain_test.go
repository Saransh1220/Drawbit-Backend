package domain

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFSMTransitionsClockAndConstraintReveal(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	started := now.Add(-120 * time.Second)
	a := Attempt{
		Status:        StatusActive,
		Mode:          ModeGuided,
		Stage:         StageHighLevelDesign,
		ActiveSeconds: 45,
		ActiveSince:   &started,
		ConstraintID:  "slow_merchant_destination",
	}

	if got := ComputeElapsedSeconds(a, now); got != 165 {
		t.Fatalf("expected 165 elapsed seconds, got %d", got)
	}
	if !ShouldRevealConstraint(a, StageHighLevelDesign, false) {
		t.Fatal("expected constraint reveal after non-skipped HLD checkpoint")
	}
	if ShouldRevealConstraint(a, StageHighLevelDesign, true) {
		t.Fatal("must not reveal constraint when HLD stage is skipped")
	}
	if ShouldRevealConstraint(a, StageInterfacesData, false) {
		t.Fatal("must not reveal constraint before HLD baseline")
	}
	revealed := now
	a.ConstraintRevealedAt = &revealed
	if ShouldRevealConstraint(a, StageHighLevelDesign, false) {
		t.Fatal("constraint must only reveal once")
	}

	a.Paused = true
	if got := ComputeElapsedSeconds(a, now.Add(5*time.Minute)); got != 45 {
		t.Fatalf("paused elapsed time must not advance, got %d", got)
	}

	a.Status = StatusFinalizing
	if err := ValidateTurnAllowed(a, TurnCheckpoint); err == nil {
		t.Fatal("finalizing attempt must reject new interactive turns")
	}
	if err := ValidateTurnAllowed(a, TurnDebrief); err != nil {
		t.Fatalf("finalizing attempt must allow debrief generation: %v", err)
	}
	a.Status = StatusCompleted
	a.ReportStatus = ReportReady
	if err := ValidateTurnAllowed(a, TurnDebrief); err == nil {
		t.Fatal("completed attempt with ready report must not regenerate debrief")
	}
}

func TestBoardValidationAndGraphOmissionCounts(t *testing.T) {
	scene := `{"version":1,"elements":[
		{"id":"el-1","type":"rectangle","x1":0,"y1":0,"x2":120,"y2":60,"text":"Order Service"},
		{"id":"el-2","type":"icon","x1":200,"y1":0,"x2":264,"y2":64,"text":"Queue","componentId":"kafka"},
		{"id":"el-3","type":"arrow","x1":120,"y1":30,"x2":200,"y2":30,"arrowLabel":"publish","startBinding":{"targetId":"el-1"},"endBinding":{"targetId":"el-2"}}
	],"notes":[]}`
	compact, count, graph, err := ValidateBoardScene(json.RawMessage(scene))
	if err != nil {
		t.Fatalf("valid scene rejected: %v", err)
	}
	if count != 3 || len(compact) == 0 {
		t.Fatalf("unexpected count=%d compact len=%d", count, len(compact))
	}
	if len(graph.Nodes) != 2 || len(graph.Edges) != 1 {
		t.Fatalf("unexpected graph projection: %+v", graph)
	}
	if graph.Edges[0].FromAlias != "n1" || graph.Edges[0].ToAlias != "n2" {
		t.Fatalf("expected bound aliases n1->n2, got %+v", graph.Edges[0])
	}

	// Reject image elements and unsafe markup.
	badImage := `{"version":1,"elements":[{"id":"img1","type":"image","x1":0,"y1":0,"x2":10,"y2":10}],"notes":[]}`
	if _, _, _, err := ValidateBoardScene(json.RawMessage(badImage)); err == nil {
		t.Fatal("expected image element to be rejected")
	}
	badXSS := `{"version":1,"elements":[{"id":"r1","type":"rectangle","text":"<script>alert(1)</script>"}],"notes":[]}`
	if _, _, _, err := ValidateBoardScene(json.RawMessage(badXSS)); err == nil {
		t.Fatal("expected unsafe HTML element text to be rejected")
	}
	// Verify omission counts when nodes exceed 75.
	var sb strings.Builder
	sb.WriteString(`{"version":1,"elements":[`)
	for i := 0; i < 80; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(fmt.Sprintf(`{"id":"n-%d","type":"rectangle","text":"Svc %d"}`, i, i))
	}
	sb.WriteString(`],"notes":[]}`)
	_, _, bigGraph, err := ValidateBoardScene(json.RawMessage(sb.String()))
	if err != nil {
		t.Fatalf("expected 80-node board to be valid: %v", err)
	}
	if len(bigGraph.Nodes) != 75 || bigGraph.OmittedNodes != 5 {
		t.Fatalf("expected 75 nodes with 5 omitted, got %d nodes and %d omitted", len(bigGraph.Nodes), bigGraph.OmittedNodes)
	}
}

func TestDebriefAggregateOmitsScoreBelowHalfWeight(t *testing.T) {
	three := 3
	four := 4
	partial := []CriterionScore{
		{DimensionID: "a", Weight: 20, Rating: RatingMeetsTarget, NumericScore: &three},
		{DimensionID: "b", Weight: 30, Rating: RatingNotObserved, NumericScore: nil},
		{DimensionID: "c", Weight: 35, Rating: RatingNotObserved, NumericScore: nil},
		{DimensionID: "d", Weight: 15, Rating: RatingStrong, NumericScore: &four},
	}
	evalW, totalW, agg := ComputeDebriefAggregate(partial)
	if evalW != 35 || totalW != 100 || agg != nil {
		t.Fatalf("expected omitted aggregate below 50%%, got eval=%d total=%d agg=%v", evalW, totalW, agg)
	}

	full := []CriterionScore{
		{DimensionID: "a", Weight: 20, Rating: RatingMeetsTarget, NumericScore: &three},
		{DimensionID: "b", Weight: 30, Rating: RatingStrong, NumericScore: &four},
		{DimensionID: "c", Weight: 35, Rating: RatingNotObserved, NumericScore: nil},
		{DimensionID: "d", Weight: 15, Rating: RatingMeetsTarget, NumericScore: &three},
	}
	evalW, totalW, agg = ComputeDebriefAggregate(full)
	if evalW != 65 || totalW != 100 || agg == nil {
		t.Fatalf("expected computed aggregate at 65%%, got eval=%d total=%d agg=%v", evalW, totalW, agg)
	}
	// (20*3 + 30*4 + 15*3) / 65 = (60+120+45)/65 = 225/65 = 3.46
	if *agg != 3.46 {
		t.Fatalf("expected 3.46, got %v", *agg)
	}
}
