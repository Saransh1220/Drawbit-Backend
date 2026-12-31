package application

import (
	"fmt"
	"strings"

	"github.com/drawbit/backend/internal/modules/ai/domain"
)

// NibToolSpec declares one self-describing capability exposed to the model (Open/Closed registry).
type NibToolSpec struct {
	Def     domain.ToolDef
	Enabled func(domain.GenerateRequest) bool
}

func hasExistingNodes(req domain.GenerateRequest) bool {
	return len(req.Nodes) > 0
}

func hasUnlockedNodes(req domain.GenerateRequest) bool {
	for _, n := range req.Nodes {
		if n.Type != "frame" && !n.Locked {
			return true
		}
	}
	return false
}

func nibToolRegistry(req domain.GenerateRequest) []NibToolSpec {
	str := map[string]any{"type": "string"}
	existingNodes := make([]string, 0, len(req.Nodes))
	for _, n := range req.Nodes {
		existingNodes = append(existingNodes, n.ID)
	}
	existingEdges := make([]string, 0, len(req.Edges))
	for _, e := range req.Edges {
		if e.ID != "" {
			existingEdges = append(existingEdges, e.ID)
		}
	}

	nodeItem := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"id", "label", "nodeKind", "tone", "lane", "componentId"},
		"properties": map[string]any{
			"id":          str,
			"label":       str,
			"nodeKind":    map[string]any{"type": "string", "enum": []string{"step", "decision", "terminal"}},
			"tone":        map[string]any{"type": "string", "enum": []string{"neutral", "success", "error"}},
			"lane":        map[string]any{"type": "string", "enum": []string{"above", "main", "below"}},
			"componentId": map[string]any{"type": "string", "description": "Optional lowercase hyphenated catalog slug from the active catalog list for concrete cloud/software components, or empty string. Leave empty for plain flowcharts, states, decisions, and outcomes. Independent of nodeKind."},
		},
	}
	edgeItem := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"id", "from", "to", "label", "role"},
		"properties": map[string]any{
			"id":    str,
			"from":  str,
			"to":    str,
			"label": str,
			"role":  map[string]any{"type": "string", "enum": []string{"primary", "error", "retry"}},
		},
	}

	targetNodeProp := str
	if len(existingNodes) > 0 {
		targetNodeProp = map[string]any{"type": "string", "enum": existingNodes}
	}
	rewireSchema := map[string]any{
		"type": "array",
		"items": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"target", "from", "to"},
			"properties": map[string]any{
				"target": str,
				"from":   str,
				"to":     str,
			},
		},
	}
	if len(existingEdges) > 0 {
		rewireSchema["items"].(map[string]any)["properties"].(map[string]any)["target"] = map[string]any{
			"type": "string",
			"enum": existingEdges,
		}
	}

	if req.NibIntent == domain.NibIntentPlayground {
		isPatchSession := isPlaygroundPatchSession(req)
		return []NibToolSpec{
			{
				Def: domain.ToolDef{
					Name:        domain.ToolProposeCheckoutPlayground,
					Description: "Propose the built-in checkout sandbox (client -> queue -> payment worker) with bounded teaching defaults.",
					Parameters: map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"title", "answer", "queueCapacity", "processingDelayMs", "retryDelayMs", "maxAttempts"},
						"properties": map[string]any{
							"title":             str,
							"answer":            str,
							"queueCapacity":     map[string]any{"type": "integer", "minimum": domain.MinCheckoutQueueCapacity, "maximum": domain.MaxCheckoutQueueCapacity},
							"processingDelayMs": map[string]any{"type": "integer", "minimum": domain.MinCheckoutProcessingDelayMs, "maximum": domain.MaxCheckoutProcessingDelayMs},
							"retryDelayMs":      map[string]any{"type": "integer", "minimum": domain.MinCheckoutRetryDelayMs, "maximum": domain.MaxCheckoutRetryDelayMs},
							"maxAttempts":       map[string]any{"type": "integer", "minimum": domain.MinCheckoutMaxAttempts, "maximum": domain.MaxCheckoutMaxAttempts},
						},
					},
				},
				Enabled: func(domain.GenerateRequest) bool { return !isPatchSession },
			},
			{
				Def: domain.ToolDef{
					Name:        domain.ToolProposePlayground,
					Description: "Propose a custom v2 playable scenario graph using allowlisted profile refs (workload_source@1, router@1, server@1, queue@1, worker@1, database@1, cache@1, external@1, decision@1, sink@1), typed ports, bounded params, and optional icon slugs.",
					Parameters: map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"id", "title", "answer", "nodes", "edges", "faults", "assumptions"},
						"properties": map[string]any{
							"id":          str,
							"title":       str,
							"answer":      str,
							"nodes":       map[string]any{"type": "array"},
							"edges":       map[string]any{"type": "array"},
							"faults":      map[string]any{"type": "array"},
							"assumptions": map[string]any{"type": "array", "items": str},
						},
					},
				},
				Enabled: func(domain.GenerateRequest) bool { return !isPatchSession },
			},
			{
				Def: domain.ToolDef{
					Name:        domain.ToolMapPlaygroundSelection,
					Description: "Bind simulation behavior profiles and ports to existing canvas element aliases from the supplied snapshot. Mark ambiguous symbols (e.g. Redis) or unbound arrows as needs_input.",
					Parameters: map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"answer", "nodes", "edges", "assumptions"},
						"properties": map[string]any{
							"answer":      str,
							"nodes":       map[string]any{"type": "array"},
							"edges":       map[string]any{"type": "array"},
							"assumptions": map[string]any{"type": "array", "items": str},
						},
					},
				},
				Enabled: func(r domain.GenerateRequest) bool { return hasExistingNodes(r) && !isPatchSession },
			},
			{
				Def: domain.ToolDef{
					Name:        domain.ToolProposePlaygroundPatch,
					Description: "Propose full bounded edits to an existing Playground v2 scenario using baseRevision. Supported ops: set_param (targetNodeId, profileRef, paramKey, paramValue), assign_profile (targetNodeId, profileRef), add_node (targetNodeId, label, profileRef, optional componentRef & params), remove_node (targetNodeId), add_edge (targetEdgeId, fromNodeId, fromPort, toNodeId, toPort, optional label/delayMs/weight), remove_edge (targetEdgeId), bind_port (targetEdgeId, fromPort/toPort), set_edge_param (targetEdgeId, label/delayMs/weight), schedule_fault (targetNodeId, faultKind, faultAtMs, faultValue), set_window (warmupMs/measurementMs/drainMs), set_seed (seed), set_title (label).",
					Parameters: map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"answer", "baseRevision", "operations", "reason"},
						"properties": map[string]any{
							"answer":       str,
							"baseRevision": map[string]any{"type": "integer", "minimum": 0},
							"operations": map[string]any{
								"type":        "array",
								"description": fmt.Sprintf("1 to %d ordered scenario edit operations.", domain.MaxPlaygroundOps),
								"items": map[string]any{
									"type":     "object",
									"required": []string{"op"},
									"properties": map[string]any{
										"op":            map[string]any{"type": "string", "enum": []string{"assign_profile", "set_param", "bind_port", "schedule_fault", "add_node", "remove_node", "add_edge", "remove_edge", "set_edge_param", "set_window", "set_seed", "set_title"}},
										"targetNodeId":  str,
										"targetEdgeId":  str,
										"label":         str,
										"profileRef":    str,
										"componentRef":  str,
										"params":        map[string]any{"type": "object"},
										"paramKey":      str,
										"paramValue":    map[string]any{},
										"fromNodeId":    str,
										"fromPort":      str,
										"toNodeId":      str,
										"toPort":        str,
										"delayMs":       map[string]any{"type": "integer"},
										"weight":        map[string]any{"type": "number"},
										"faultKind":     map[string]any{"type": "string"},
										"faultAtMs":     map[string]any{"type": "integer"},
										"faultValue":    map[string]any{"type": "number"},
										"warmupMs":      map[string]any{"type": "integer"},
										"measurementMs": map[string]any{"type": "integer"},
										"drainMs":       map[string]any{"type": "integer"},
										"seed":          map[string]any{"type": "integer"},
									},
								},
							},
							"reason": str,
						},
					},
				},
				Enabled: func(domain.GenerateRequest) bool { return true },
			},
			{
				Def: domain.ToolDef{
					Name:        domain.ToolAskClarification,
					Description: "Ask one short clarifying question with 0-4 clickable reply options when direction, role, units, or user intent is ambiguous.",
					Parameters: map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"question", "options"},
						"properties": map[string]any{
							"question": str,
							"options":  map[string]any{"type": "array", "items": str},
						},
					},
				},
				Enabled: func(domain.GenerateRequest) bool { return true },
			},
		}
	}

	return []NibToolSpec{
		{
			Def: domain.ToolDef{
				Name:        domain.ToolCreateDiagram,
				Description: "Draw a new architecture diagram, flowchart, or workflow with clean orthogonal layout (diagram shapes and connectors only — no title/subtitle banner text on the canvas). Model exact call topology and trust boundaries: when one gateway, facade, or hub calls multiple internal services, fan out directly from that hub (hub -> S1, hub -> S2, ...) — NEVER chain independent services sequentially (S1 -> S2 -> ...). Never invent frameworks or products the user did not mention. Include 9-18 concise nodes with decisions, parallel paths, and error/retry branches where relevant; use terminal only for 1-2 start/end endpoints.",
				Parameters: map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"answer", "nodes", "edges"},
					"properties": map[string]any{
						"answer": str,
						"nodes":  map[string]any{"type": "array", "items": nodeItem},
						"edges":  map[string]any{"type": "array", "items": edgeItem},
					},
				},
			},
			Enabled: func(domain.GenerateRequest) bool { return true },
		},
		{
			Def: domain.ToolDef{
				Name:        domain.ToolCreateMermaidDiagram,
				Description: "Draw a multi-actor protocol timeline (sequenceDiagram), database schema (erDiagram), classDiagram, or stateDiagram-v2 using plain Mermaid syntax (diagram only — no title/subtitle banner text, markdown fences, HTML, URLs, or %% directives).",
				Parameters: map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"answer", "mermaid"},
					"properties": map[string]any{
						"answer":  str,
						"mermaid": str,
					},
				},
			},
			Enabled: func(domain.GenerateRequest) bool { return true },
		},
		{
			Def: domain.ToolDef{
				Name:        domain.ToolExplainNodes,
				Description: "Explain existing canvas nodes in flow order, attaching concise per-node focus reasons and optional Markdown mini-notes (max 900 chars). Use supplied n* aliases.",
				Parameters: map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"answer", "focus"},
					"properties": map[string]any{
						"answer": str,
						"focus": map[string]any{
							"type": "array",
							"items": map[string]any{
								"type":                 "object",
								"additionalProperties": false,
								"required":             []string{"target", "reason", "markdown"},
								"properties": map[string]any{
									"target":   targetNodeProp,
									"reason":   str,
									"markdown": str,
								},
							},
						},
					},
				},
			},
			Enabled: hasExistingNodes,
		},
		{
			Def: domain.ToolDef{
				Name:        domain.ToolAddSteps,
				Description: "Expand an existing diagram by adding ONLY brand-new nodes using fresh ids p1, p2, p3... (never repeat existing n* ids in nodes[]). Connect them via edges[] and rewires[] (existing edge id only). To insert p1 between n2 and n3 linked by edge a2, rewire a2 to p1 and add edge p1->n3.",
				Parameters: map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"answer", "nodes", "edges", "rewires"},
					"properties": map[string]any{
						"answer":  str,
						"nodes":   map[string]any{"type": "array", "items": nodeItem},
						"edges":   map[string]any{"type": "array", "items": edgeItem},
						"rewires": rewireSchema,
					},
				},
			},
			Enabled: hasExistingNodes,
		},
		{
			Def: domain.ToolDef{
				Name:        domain.ToolRecolorShapes,
				Description: "Change fillColor, strokeColor, or textColor of existing unlocked shapes using strict #RRGGBB hex codes (leave unchanged fields as empty string). Keep text readable for the active theme.",
				Parameters: map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"answer", "styles"},
					"properties": map[string]any{
						"answer": str,
						"styles": map[string]any{
							"type": "array",
							"items": map[string]any{
								"type":                 "object",
								"additionalProperties": false,
								"required":             []string{"target", "fillColor", "strokeColor", "textColor"},
								"properties": map[string]any{
									"target":      targetNodeProp,
									"fillColor":   str,
									"strokeColor": str,
									"textColor":   str,
								},
							},
						},
					},
				},
			},
			Enabled: hasUnlockedNodes,
		},
		{
			Def: domain.ToolDef{
				Name:        domain.ToolRenameShapes,
				Description: "Rename visible text labels of existing unlocked shapes. Never put color codes or style instructions inside labels.",
				Parameters: map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"answer", "edits"},
					"properties": map[string]any{
						"answer": str,
						"edits": map[string]any{
							"type": "array",
							"items": map[string]any{
								"type":                 "object",
								"additionalProperties": false,
								"required":             []string{"target", "label"},
								"properties": map[string]any{
									"target": targetNodeProp,
									"label":  str,
								},
							},
						},
					},
				},
			},
			Enabled: hasUnlockedNodes,
		},
		{
			Def: domain.ToolDef{
				Name:        domain.ToolMoveShapes,
				Description: "Shift existing unlocked shapes relative to another node (only when the user explicitly asks to reposition shapes).",
				Parameters: map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"answer", "moves"},
					"properties": map[string]any{
						"answer": str,
						"moves": map[string]any{
							"type": "array",
							"items": map[string]any{
								"type":                 "object",
								"additionalProperties": false,
								"required":             []string{"target", "near", "direction"},
								"properties": map[string]any{
									"target":    targetNodeProp,
									"near":      str,
									"direction": map[string]any{"type": "string", "enum": []string{"left", "right", "up", "down"}},
								},
							},
						},
					},
				},
			},
			Enabled: hasUnlockedNodes,
		},
		{
			Def: domain.ToolDef{
				Name:        domain.ToolCreateNote,
				Description: "Draft a structured Markdown note for the user's Notes panel when documentation, design tradeoffs, or a detailed summary is requested or helpful.",
				Parameters: map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"title", "markdown"},
					"properties": map[string]any{
						"title":    str,
						"markdown": str,
					},
				},
			},
			Enabled: func(domain.GenerateRequest) bool { return true },
		},
		{
			Def: domain.ToolDef{
				Name:        domain.ToolAskClarification,
				Description: "Ask one short clarifying question with 0-4 clickable reply options when the user's intent, target selection, or need to include an unattached note (see availableNotes) is ambiguous. Never combine with edit or diagram tools.",
				Parameters: map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"question", "options"},
					"properties": map[string]any{
						"question": str,
						"options":  map[string]any{"type": "array", "items": str},
					},
				},
			},
			Enabled: func(domain.GenerateRequest) bool { return true },
		},
	}
}

func enabledNibTools(req domain.GenerateRequest) []domain.ToolDef {
	registry := nibToolRegistry(req)
	defs := make([]domain.ToolDef, 0, len(registry))
	for _, spec := range registry {
		if spec.Enabled(req) {
			defs = append(defs, spec.Def)
		}
	}
	return defs
}

func isPlaygroundPatchSession(req domain.GenerateRequest) bool {
	return req.NibIntent == domain.NibIntentPlayground &&
		(req.PlaygroundEdit != nil || (len(req.Nodes) > 0 && strings.Contains(req.Prompt, "Playground scenario snapshot (revision ")))
}

func nibToolStatus(name string) string {
	switch name {
	case domain.ToolCreateDiagram, domain.ToolCreateMermaidDiagram, domain.ToolAddSteps,
		domain.ToolRecolorShapes, domain.ToolRenameShapes, domain.ToolMoveShapes,
		domain.ToolProposeCheckoutPlayground, domain.ToolProposePlayground,
		domain.ToolMapPlaygroundSelection, domain.ToolProposePlaygroundPatch:
		return "sketching"
	case domain.ToolAskClarification:
		return "clarifying"
	default:
		return "explaining"
	}
}
