package application

import (
	"encoding/json"
	"strings"

	aiDomain "github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/modules/interview/domain"
)

const (
	toolLookupInterviewFact   = "lookup_interview_fact"
	toolReadBoardEvidence     = "read_board_evidence"
	toolReadRecentCheckpoints = "read_recent_checkpoints"
	toolGetRubricSlice        = "get_rubric_slice"
	toolSubmitInterviewer     = "submit_interviewer_turn"
	toolSubmitDebrief         = "submit_debrief"
)

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func readToolDefs(turnType domain.TurnType) []aiDomain.ToolDef {
	defs := []aiDomain.ToolDef{
		{
			Name:        toolLookupInterviewFact,
			Description: "Look up canonical interviewer-held problem facts (volume, scale, latency SLA, thumbnail/payload sizes, retention, security, scope) using 1-4 short keywords like ['volume', 'upload', 'thumbnail', 'sla', 'scope'].",
			Parameters: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"topics"},
				"properties": map[string]any{
					"topics": map[string]any{
						"type":     "array",
						"items":    map[string]any{"type": "string"},
						"maxItems": 4,
					},
				},
			},
		},
		{
			Name:        toolReadBoardEvidence,
			Description: "Inspect scoped board node/edge labels and connections from the bound attempt revision.",
			Parameters: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"refs"},
				"properties": map[string]any{
					"refs": map[string]any{
						"type":     "array",
						"items":    map[string]any{"type": "string"},
						"maxItems": 6,
					},
				},
			},
		},
		{
			Name:        toolReadRecentCheckpoints,
			Description: "Read up to 3 bounded committed checkpoint summaries with omission counts.",
			Parameters: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"limit"},
				"properties": map[string]any{
					"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 3},
				},
			},
		},
	}
	if turnType == domain.TurnCheckpoint || turnType == domain.TurnDebrief {
		defs = append(defs, aiDomain.ToolDef{
			Name:        toolGetRubricSlice,
			Description: "Read the bounded rubric criteria relevant to the current stage or final debrief.",
			Parameters: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"stage"},
				"properties": map[string]any{
					"stage": strProp("Stage ID to fetch rubric criteria for, or empty string for current stage."),
				},
			},
		})
	}
	return defs
}

func submitInterviewerToolDef() aiDomain.ToolDef {
	return aiDomain.ToolDef{
		Name:        toolSubmitInterviewer,
		Description: "Submit the single validated interviewer response for this turn.",
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"intent", "reply", "strength", "gap", "nextQuestion", "readyToAdvance", "itemUpdates", "factIds", "evidenceRefs"},
			"properties": map[string]any{
				"intent": map[string]any{
					"type": "string",
					"enum": []string{"clarification", "follow_up", "guided_feedback", "recap"},
				},
				"reply":          strProp("Concise interviewer message (1-4 sentences, plain text). Answer clarifying questions directly using lookup_interview_fact results; never leak internal fact or criterion IDs."),
				"strength":       strProp("Specific strength observed on a guided checkpoint, or empty string if none."),
				"gap":            strProp("Specific missing reasoning or gap on a guided checkpoint, or empty string if none."),
				"nextQuestion":   strProp("At most one focused follow-up targeting one item in session.coverage.missingItemIds, or empty string if readyToAdvance is true or none."),
				"readyToAdvance": map[string]any{"type": "boolean", "description": "True when all required stage items are covered or session.stagePolicy.isFinalCheckpoint is true (always false on wrap_debrief)."},
				"itemUpdates": map[string]any{
					"type":        "array",
					"description": "Coverage evaluations for exact IDs from session.coverage.requiredItems only; empty array on clarification turns.",
					"maxItems":    8,
					"items": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"id", "status"},
						"properties": map[string]any{
							"id":     strProp("Exact criterion ID from session.coverage.requiredItems."),
							"status": map[string]any{"type": "string", "enum": []string{"covered", "missing"}},
						},
					},
				},
				"factIds": map[string]any{
					"type":        "array",
					"description": "IDs returned by lookup_interview_fact used in this reply, or empty array.",
					"items":       map[string]any{"type": "string"},
					"maxItems":    4,
				},
				"evidenceRefs": map[string]any{
					"type":        "array",
					"description": "Scoped board/checkpoint IDs referenced, or empty array.",
					"items":       map[string]any{"type": "string"},
					"maxItems":    6,
				},
			},
		},
	}
}

func submitDebriefToolDef() aiDomain.ToolDef {
	pointSchema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"title", "detail", "evidenceRefs"},
		"properties": map[string]any{
			"title":        strProp("Short headline."),
			"detail":       strProp("Concrete evidence-backed coaching point."),
			"evidenceRefs": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 4},
		},
	}
	return aiDomain.ToolDef{
		Name:        toolSubmitDebrief,
		Description: "Submit the final structured coaching debrief report.",
		Parameters: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"summary", "criteria", "strengths", "gaps", "tradeOffs", "nextTargets", "unavailableEvidence"},
			"properties": map[string]any{
				"summary": strProp("Concise overall coaching summary."),
				"criteria": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"dimensionId", "rating", "reason", "alternatives", "evidenceRefs"},
						"properties": map[string]any{
							"dimensionId":  strProp("Exact rubric dimension ID."),
							"rating":       map[string]any{"type": "string", "enum": []string{"not_observed", "needs_work", "developing", "meets_target", "strong"}},
							"reason":       strProp("Grounded justification citing submitted evidence."),
							"alternatives": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 3},
							"evidenceRefs": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 4},
						},
					},
				},
				"strengths": map[string]any{"type": "array", "items": pointSchema, "maxItems": 4},
				"gaps":      map[string]any{"type": "array", "items": pointSchema, "maxItems": 4},
				"tradeOffs": map[string]any{"type": "array", "items": pointSchema, "maxItems": 4},
				"nextTargets": map[string]any{
					"type":     "array",
					"maxItems": 2,
					"items": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"kind", "title", "description", "questionSlug"},
						"properties": map[string]any{
							"kind":         map[string]any{"type": "string", "enum": []string{"board_experiment", "question"}},
							"title":        strProp("Actionable practice target."),
							"description":  strProp("Concrete exercise description."),
							"questionSlug": strProp("Related question slug, or empty string if none."),
						},
					},
				},
				"unavailableEvidence": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 6},
			},
		},
	}
}

type factLookupResult struct {
	Facts  []domain.DisclosedFactView `json:"facts"`
	Status string                     `json:"status"`
}

func resolveFacts(q domain.QuestionManifest, stage domain.Stage, argsJSON string) factLookupResult {
	var args struct {
		Topics []string `json:"topics"`
	}
	if json.Unmarshal([]byte(argsJSON), &args) != nil {
		return factLookupResult{Status: "invalid_args"}
	}
	maxStageIdx := domain.StageIndex(stage)
	if maxStageIdx < 0 {
		maxStageIdx = 0
	}
	matched := make([]domain.DisclosedFactView, 0, 4)
	seen := make(map[string]bool)
	for _, rawTopic := range args.Topics {
		needle := strings.ToLower(strings.TrimSpace(rawTopic))
		if needle == "" {
			continue
		}
		for _, f := range q.Facts {
			if seen[f.ID] {
				continue
			}
			// Allow facts for current/earlier stages, or interfaces/data when asking directly during brief.
			if domain.StageIndex(f.RelatedStage) > maxStageIdx+1 {
				continue
			}
			hit := strings.EqualFold(f.ID, needle) || strings.Contains(strings.ToLower(f.Category), needle)
			if !hit {
				for _, t := range f.Topics {
					tl := strings.ToLower(t)
					if strings.Contains(tl, needle) || strings.Contains(needle, tl) {
						hit = true
						break
					}
				}
			}
			if hit {
				seen[f.ID] = true
				matched = append(matched, domain.DisclosedFactView{
					ID:       f.ID,
					Category: f.Category,
					Answer:   f.CanonicalAnswer,
				})
				if len(matched) >= 4 {
					break
				}
			}
		}
	}
	if len(matched) == 0 {
		return factLookupResult{
			Facts:  []domain.DisclosedFactView{},
			Status: "No fixed fact exists for that topic; tell the candidate they may choose a reasonable assumption and name the trade-off.",
		}
	}
	return factLookupResult{Facts: matched, Status: "ok"}
}

func resolveBoardEvidence(graph domain.BoardGraph, checkpoints []domain.Checkpoint, argsJSON string) map[string]any {
	var args struct {
		Refs []string `json:"refs"`
	}
	_ = json.Unmarshal([]byte(argsJSON), &args)
	nodeList := make([]map[string]any, 0, 6)
	edgeList := make([]map[string]any, 0, 6)
	seen := make(map[string]bool)
	matchRef := func(ref string) bool {
		if len(args.Refs) == 0 {
			return true
		}
		for _, r := range args.Refs {
			if strings.EqualFold(strings.TrimSpace(r), ref) {
				return true
			}
		}
		return false
	}
	for _, n := range graph.Nodes {
		if len(nodeList) >= 6 {
			break
		}
		if (matchRef(n.Alias) || matchRef(n.ElementID) || matchRef(n.Label)) && !seen[n.Alias] {
			seen[n.Alias] = true
			nodeList = append(nodeList, map[string]any{
				"alias":       n.Alias,
				"elementId":   n.ElementID,
				"type":        n.Type,
				"label":       n.Label,
				"componentId": n.ComponentID,
			})
		}
	}
	for _, e := range graph.Edges {
		if len(edgeList) >= 6 {
			break
		}
		if (matchRef(e.Alias) || matchRef(e.ElementID)) && !seen[e.Alias] {
			seen[e.Alias] = true
			edgeList = append(edgeList, map[string]any{
				"alias":     e.Alias,
				"elementId": e.ElementID,
				"fromAlias": e.FromAlias,
				"toAlias":   e.ToAlias,
				"label":     e.Label,
			})
		}
	}
	return map[string]any{
		"nodes":           nodeList,
		"edges":           edgeList,
		"omittedNodes":    graph.OmittedNodes,
		"omittedEdges":    graph.OmittedEdges,
		"checkpointCount": len(checkpoints),
	}
}

func resolveRecentCheckpoints(checkpoints []domain.Checkpoint, argsJSON string) map[string]any {
	var args struct {
		Limit int `json:"limit"`
	}
	_ = json.Unmarshal([]byte(argsJSON), &args)
	limit := args.Limit
	if limit <= 0 || limit > domain.MaxRecentCheckpoints {
		limit = domain.MaxRecentCheckpoints
	}
	start := 0
	omitted := 0
	if len(checkpoints) > limit {
		start = len(checkpoints) - limit
		omitted = start
	}
	items := make([]map[string]any, 0, limit)
	for _, cp := range checkpoints[start:] {
		items = append(items, map[string]any{
			"checkpointId":  cp.ID,
			"stage":         cp.Stage,
			"stageRevision": cp.StageRevision,
			"skipped":       cp.Skipped,
			"boardRevision": cp.BoardRevision,
			"summaryText":   cp.SummaryText,
			"nodeCount":     len(cp.Graph.Nodes),
			"edgeCount":     len(cp.Graph.Edges),
		})
	}
	return map[string]any{
		"checkpoints": items,
		"omitted":     omitted,
	}
}

func resolveRubricSlice(q domain.QuestionManifest, stage domain.Stage, includeAll bool, argsJSON string) map[string]any {
	var args struct {
		Stage string `json:"stage"`
	}
	_ = json.Unmarshal([]byte(argsJSON), &args)
	targetStage := stage
	if s := domain.Stage(strings.TrimSpace(args.Stage)); domain.IsValidStage(s) {
		targetStage = s
	}
	items := make([]map[string]any, 0, len(q.Rubric))
	for _, d := range q.Rubric {
		match := includeAll
		if !match {
			for _, st := range d.Stages {
				if st == targetStage {
					match = true
					break
				}
			}
		}
		if !match {
			continue
		}
		entry := map[string]any{
			"dimensionId":         d.ID,
			"title":               d.Title,
			"weight":              d.Weight,
			"minimumEvidence":     d.MinimumEvidence,
			"followUpFocus":       d.FollowUpFocus,
			"alternateApproaches": d.AlternateApproaches,
		}
		if includeAll {
			entry["anchors"] = d.Anchors
			entry["commonOmissions"] = d.CommonOmissions
		} else {
			// Coaching roles receive target anchor description only—never full grading key.
			entry["focusHint"] = d.FollowUpFocus
		}
		items = append(items, entry)
	}
	return map[string]any{"criteria": items}
}

// buildEvidenceRefIndex maps known node/edge aliases, element IDs, and checkpoint IDs to safe FocusRefs.
func buildEvidenceRefIndex(liveGraph domain.BoardGraph, checkpoints []domain.Checkpoint) map[string]domain.FocusRef {
	idx := make(map[string]domain.FocusRef)
	addGraph := func(cpID string, g domain.BoardGraph) {
		for _, n := range g.Nodes {
			ref := domain.FocusRef{
				CheckpointID: cpID,
				ElementID:    n.ElementID,
				Alias:        n.Alias,
				Label:        n.Label,
				Kind:         "board_element",
			}
			if cpID != "" {
				idx[strings.ToLower(cpID+":"+n.Alias)] = ref
				idx[strings.ToLower(cpID+":"+n.ElementID)] = ref
			}
			idx[strings.ToLower(n.Alias)] = ref
			idx[strings.ToLower(n.ElementID)] = ref
		}
		for _, e := range g.Edges {
			ref := domain.FocusRef{
				CheckpointID: cpID,
				ElementID:    e.ElementID,
				Alias:        e.Alias,
				Label:        e.Label,
				Kind:         "board_element",
			}
			if cpID != "" {
				idx[strings.ToLower(cpID+":"+e.Alias)] = ref
				idx[strings.ToLower(cpID+":"+e.ElementID)] = ref
			}
			idx[strings.ToLower(e.Alias)] = ref
			idx[strings.ToLower(e.ElementID)] = ref
		}
	}
	addGraph("", liveGraph)
	for _, cp := range checkpoints {
		idx[strings.ToLower(cp.ID)] = domain.FocusRef{
			CheckpointID: cp.ID,
			Label:        string(cp.Stage),
			Kind:         "checkpoint",
			Excerpt:      sanitizeDisplayText(cp.SummaryText, 240),
		}
		addGraph(cp.ID, cp.Graph)
	}
	return idx
}

func resolveFocusRefs(raw []string, idx map[string]domain.FocusRef, max int) []domain.FocusRef {
	out := make([]domain.FocusRef, 0, len(raw))
	seen := make(map[string]bool)
	for _, item := range raw {
		key := strings.ToLower(strings.TrimSpace(item))
		if key == "" || seen[key] {
			continue
		}
		if ref, ok := idx[key]; ok {
			seen[key] = true
			out = append(out, ref)
			if len(out) >= max {
				break
			}
		}
	}
	return out
}
