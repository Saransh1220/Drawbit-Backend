package application

import "github.com/drawbit/backend/internal/modules/ai/domain"

func schemaForMode(mode domain.Mode) (string, map[string]any) {
	switch mode {
	case domain.ModeSketch:
		return "drawbit_sketch_v1", map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"answer", "sketch"},
			"properties": map[string]any{
				"answer": map[string]any{"type": "string"},
				"sketch": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"elements"},
					"properties": map[string]any{
						"elements": map[string]any{
							"type": "array",
							"items": map[string]any{
								"type":                 "object",
								"additionalProperties": false,
								"required":             []string{"type", "x1", "y1", "x2", "y2"},
								"properties": map[string]any{
									"type": map[string]any{
										"type": "string",
										"enum": []string{
											"rectangle", "diamond", "ellipse", "line", "arrow", "freedraw", "text",
											"stadium", "subroutine", "cylinder", "circle", "doublecircle", "hexagon",
											"parallelogram", "parallelogram_alt", "trapezoid", "trapezoid_alt", "asymmetric",
										},
									},
									"x1":              map[string]any{"type": "number"},
									"y1":              map[string]any{"type": "number"},
									"x2":              map[string]any{"type": "number"},
									"y2":              map[string]any{"type": "number"},
									"text":            map[string]any{"type": "string"},
									"arrowLabel":      map[string]any{"type": "string"},
									"strokeColor":     map[string]any{"type": "string"},
									"backgroundColor": map[string]any{"type": "string"},
									"strokeWidth":     map[string]any{"type": "number"},
									"strokeStyle":     map[string]any{"type": "string", "enum": []string{"solid", "dashed", "dotted"}},
									"strokeOpacity":   map[string]any{"type": "number"},
									"cornerRadius":    map[string]any{"type": "number"},
									"fillStyle":       map[string]any{"type": "string", "enum": []string{"solid", "sketch"}},
									"fillSketchiness": map[string]any{"type": "number"},
									"fillOpacity":     map[string]any{"type": "number"},
									"roughness":       map[string]any{"type": "number"},
									"fontSize":        map[string]any{"type": "number"},
									"points": map[string]any{
										"type": "array",
										"items": map[string]any{
											"type":                 "object",
											"additionalProperties": false,
											"required":             []string{"x", "y"},
											"properties": map[string]any{
												"x": map[string]any{"type": "number"},
												"y": map[string]any{"type": "number"},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		}
	case domain.ModeNodeDocs:
		return "drawbit_node_docs_v1", map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"nodeDocs"},
			"properties": map[string]any{
				"nodeDocs": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"nodeId", "markdown"},
						"properties": map[string]any{
							"nodeId":   map[string]any{"type": "string"},
							"markdown": map[string]any{"type": "string"},
						},
					},
				},
			},
		}
	default:
		return "drawbit_diagram_v1", map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"mermaid", "markdown", "answer"},
			"properties": map[string]any{
				"mermaid":  map[string]any{"type": "string"},
				"markdown": map[string]any{"type": "string"},
				"answer":   map[string]any{"type": "string"},
			},
		}
	}
}
