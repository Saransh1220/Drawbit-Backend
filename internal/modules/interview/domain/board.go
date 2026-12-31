package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	allowedBoardElementTypes = map[string]bool{
		"line":              true,
		"arrow":             true,
		"freedraw":          true,
		"icon":              true,
		"note":              true,
		"rectangle":         true,
		"diamond":           true,
		"ellipse":           true,
		"text":              true,
		"stadium":           true,
		"subroutine":        true,
		"cylinder":          true,
		"circle":            true,
		"doublecircle":      true,
		"hexagon":           true,
		"parallelogram":     true,
		"parallelogram_alt": true,
		"trapezoid":         true,
		"trapezoid_alt":     true,
		"asymmetric":        true,
		"frame":             true,
	}
	graphNodeTypes = map[string]bool{
		"rectangle":         true,
		"diamond":           true,
		"ellipse":           true,
		"text":              true,
		"stadium":           true,
		"subroutine":        true,
		"cylinder":          true,
		"circle":            true,
		"doublecircle":      true,
		"hexagon":           true,
		"parallelogram":     true,
		"parallelogram_alt": true,
		"trapezoid":         true,
		"trapezoid_alt":     true,
		"asymmetric":        true,
		"frame":             true,
		"icon":              true,
	}
	unsafeHTMLPattern   = regexp.MustCompile(`(?i)<\s*/?\s*(script|iframe|object|embed|svg|img|style|link|meta|form|input|a|div|span|body|html)\b`)
	unsafeEventPattern  = regexp.MustCompile(`(?i)\bon[a-z]+\s*=`)
	unsafeSchemePattern = regexp.MustCompile(`(?i)\b(javascript|vbscript|data)\s*:`)
)

// EmptyBoardSceneJSON returns the canonical blank Drawbit scene payload.
func EmptyBoardSceneJSON() json.RawMessage {
	return json.RawMessage(`{"version":1,"elements":[],"notes":[]}`)
}

// ValidateTextSafe checks bounded plain text / safe Markdown without HTML tags, event handlers, or dangerous URI schemes.
func ValidateTextSafe(value string, maxRunes int) (string, bool) {
	trimmed := strings.TrimSpace(value)
	if utf8.RuneCountInString(trimmed) > maxRunes {
		return "", false
	}
	if unsafeHTMLPattern.MatchString(trimmed) || unsafeEventPattern.MatchString(trimmed) || unsafeSchemePattern.MatchString(trimmed) {
		return "", false
	}
	return trimmed, true
}

func isFiniteInRange(v float64, minVal, maxVal float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= minVal && v <= maxVal
}

type rawBinding struct {
	TargetID string `json:"targetId"`
}

type rawBoardPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type rawBoardElement struct {
	ID           string          `json:"id"`
	Type         string          `json:"type"`
	X1           *float64        `json:"x1"`
	Y1           *float64        `json:"y1"`
	X2           *float64        `json:"x2"`
	Y2           *float64        `json:"y2"`
	Text         string          `json:"text"`
	ArrowLabel   string          `json:"arrowLabel"`
	ComponentID  string          `json:"componentId"`
	AssetID      string          `json:"assetId"`
	Points       []rawBoardPoint `json:"points"`
	StartBinding *rawBinding     `json:"startBinding"`
	EndBinding   *rawBinding     `json:"endBinding"`
	Src          string          `json:"src"`
	URL          string          `json:"url"`
}

// ValidateBoardScene strictly validates an attempt-owned Drawbit native scene JSON payload,
// rejects unsupported media/image elements, enforces size/coordinate/point bounds, and returns
// compact scene JSON, element count, and the bounded graph projection.
func ValidateBoardScene(raw json.RawMessage) (json.RawMessage, int, BoardGraph, error) {
	if len(raw) == 0 {
		return nil, 0, BoardGraph{}, ErrValidation("Board scene payload is required.")
	}
	if len(raw) > MaxBoardBytes {
		return nil, 0, BoardGraph{}, ErrPayloadTooLarge("Board scene exceeds the 512 KiB limit.")
	}
	if !utf8.Valid(raw) {
		return nil, 0, BoardGraph{}, ErrValidation("Board scene must be valid UTF-8.")
	}

	var scene struct {
		Version  int               `json:"version"`
		Elements []json.RawMessage `json:"elements"`
		Notes    []json.RawMessage `json:"notes"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&scene); err != nil {
		return nil, 0, BoardGraph{}, ErrValidation("Board scene must be a valid version 1 object with elements and notes.")
	}
	if scene.Version != 1 || scene.Elements == nil || scene.Notes == nil {
		return nil, 0, BoardGraph{}, ErrValidation("Board scene must contain version 1, elements, and notes.")
	}
	if len(scene.Elements) > MaxBoardElements {
		return nil, 0, BoardGraph{}, ErrValidation(fmt.Sprintf("Board cannot exceed %d elements.", MaxBoardElements))
	}
	if len(scene.Notes) > MaxBoardNotes {
		return nil, 0, BoardGraph{}, ErrValidation(fmt.Sprintf("Board cannot exceed %d notes.", MaxBoardNotes))
	}

	seenIDs := make(map[string]bool, len(scene.Elements))
	parsedElements := make([]rawBoardElement, 0, len(scene.Elements))
	for _, rawEl := range scene.Elements {
		if len(rawEl) == 0 || rawEl[0] != '{' {
			return nil, 0, BoardGraph{}, ErrValidation("Each board element must be a JSON object.")
		}
		var el rawBoardElement
		if err := json.Unmarshal(rawEl, &el); err != nil {
			return nil, 0, BoardGraph{}, ErrValidation("A board element could not be decoded.")
		}
		el.ID = strings.TrimSpace(el.ID)
		el.Type = strings.TrimSpace(el.Type)
		if el.ID == "" || len(el.ID) > MaxElementIDLength || seenIDs[el.ID] {
			return nil, 0, BoardGraph{}, ErrValidation("Each board element must have a unique, bounded id.")
		}
		if el.Type == "image" || el.Src != "" || el.URL != "" {
			return nil, 0, BoardGraph{}, ErrValidation("Image elements and external media URLs are not allowed on interview boards.")
		}
		if !allowedBoardElementTypes[el.Type] {
			return nil, 0, BoardGraph{}, ErrValidation("A board element uses an unsupported type.")
		}
		for _, coord := range []*float64{el.X1, el.Y1, el.X2, el.Y2} {
			if coord != nil && !isFiniteInRange(*coord, -MaxBoardCoord, MaxBoardCoord) {
				return nil, 0, BoardGraph{}, ErrValidation("A board element coordinate is out of range.")
			}
		}
		if len(el.Points) > MaxBoardStrokePoints {
			return nil, 0, BoardGraph{}, ErrValidation("A stroke element exceeds the maximum point limit.")
		}
		for _, pt := range el.Points {
			if !isFiniteInRange(pt.X, -MaxBoardCoord, MaxBoardCoord) || !isFiniteInRange(pt.Y, -MaxBoardCoord, MaxBoardCoord) {
				return nil, 0, BoardGraph{}, ErrValidation("A stroke point coordinate is out of range.")
			}
		}
		if _, ok := ValidateTextSafe(el.Text, MaxBoardStringRunes); !ok {
			return nil, 0, BoardGraph{}, ErrValidation("A board element text exceeds limits or contains unsafe content.")
		}
		if _, ok := ValidateTextSafe(el.ArrowLabel, MaxEdgeLabelRunes); !ok {
			return nil, 0, BoardGraph{}, ErrValidation("An arrow label exceeds limits or contains unsafe content.")
		}
		if len(el.ComponentID) > 64 {
			return nil, 0, BoardGraph{}, ErrValidation("A componentId exceeds maximum length.")
		}
		seenIDs[el.ID] = true
		parsedElements = append(parsedElements, el)
	}

	for _, rawNote := range scene.Notes {
		if len(rawNote) == 0 || rawNote[0] != '{' {
			return nil, 0, BoardGraph{}, ErrValidation("Each note must be a JSON object.")
		}
		var note struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Text  string `json:"text"`
		}
		if err := json.Unmarshal(rawNote, &note); err != nil {
			return nil, 0, BoardGraph{}, ErrValidation("A board note could not be decoded.")
		}
		if len(note.ID) > MaxElementIDLength {
			return nil, 0, BoardGraph{}, ErrValidation("A note id exceeds maximum length.")
		}
		if _, ok := ValidateTextSafe(note.Title, 160); !ok {
			return nil, 0, BoardGraph{}, ErrValidation("A note title is invalid or unsafe.")
		}
		if _, ok := ValidateTextSafe(note.Text, 8000); !ok {
			return nil, 0, BoardGraph{}, ErrValidation("A note body is invalid or unsafe.")
		}
	}

	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return nil, 0, BoardGraph{}, ErrValidation("Board scene JSON could not be compacted.")
	}
	graph := ProjectBoardGraph(parsedElements)
	return json.RawMessage(compact.Bytes()), len(parsedElements), graph, nil
}

// ProjectBoardGraphFromScene decodes a stored scene and builds a bounded graph projection.
func ProjectBoardGraphFromScene(raw json.RawMessage) BoardGraph {
	var scene struct {
		Elements []rawBoardElement `json:"elements"`
	}
	if err := json.Unmarshal(raw, &scene); err != nil {
		return BoardGraph{}
	}
	return ProjectBoardGraph(scene.Elements)
}

// ProjectBoardGraph produces a bounded topology (<= 75 nodes, <= 150 edges) with explicit omission counts.
func ProjectBoardGraph(elements []rawBoardElement) BoardGraph {
	graph := BoardGraph{
		Nodes:        make([]ProjectedNode, 0),
		Edges:        make([]ProjectedEdge, 0),
		ElementCount: len(elements),
	}
	idToAlias := make(map[string]string, len(elements))
	totalLabelRunes := 0
	for _, el := range elements {
		if !graphNodeTypes[el.Type] {
			continue
		}
		if len(graph.Nodes) >= MaxProjectedNodes {
			graph.OmittedNodes++
			continue
		}
		alias := fmt.Sprintf("n%d", len(graph.Nodes)+1)
		idToAlias[el.ID] = alias
		labelCap := MaxNodeLabelRunes
		if el.Type == "text" {
			labelCap = MaxTextNodeLabelRunes
		}
		if remaining := MaxTotalProjectedLabelRunes - totalLabelRunes; remaining < labelCap {
			if remaining < 0 {
				labelCap = 0
			} else {
				labelCap = remaining
			}
		}
		label := truncateRunes(strings.TrimSpace(el.Text), labelCap)
		if label == "" {
			label = truncateRunes(strings.TrimSpace(el.ArrowLabel), labelCap)
		}
		totalLabelRunes += utf8.RuneCountInString(label)
		componentID := strings.TrimSpace(el.ComponentID)
		if componentID == "" && el.Type == "icon" {
			componentID, _ = ValidateTextSafe(el.AssetID, MaxNodeLabelRunes)
		}
		graph.Nodes = append(graph.Nodes, ProjectedNode{
			Alias:       alias,
			ElementID:   el.ID,
			Type:        el.Type,
			Label:       label,
			ComponentID: componentID,
		})
	}
	for _, el := range elements {
		if el.Type != "arrow" && el.Type != "line" {
			continue
		}
		fromID := ""
		toID := ""
		if el.StartBinding != nil {
			fromID = strings.TrimSpace(el.StartBinding.TargetID)
		}
		if el.EndBinding != nil {
			toID = strings.TrimSpace(el.EndBinding.TargetID)
		}
		if fromID == "" && toID == "" {
			continue
		}
		if len(graph.Edges) >= MaxProjectedEdges {
			graph.OmittedEdges++
			continue
		}
		alias := fmt.Sprintf("e%d", len(graph.Edges)+1)
		graph.Edges = append(graph.Edges, ProjectedEdge{
			Alias:     alias,
			ElementID: el.ID,
			FromAlias: idToAlias[fromID],
			ToAlias:   idToAlias[toID],
			FromID:    fromID,
			ToID:      toID,
			Label:     truncateRunes(strings.TrimSpace(el.ArrowLabel), MaxEdgeLabelRunes),
		})
	}
	return graph
}

// HasAnswerEvidence reports whether a board-only submission contains something reviewable.
func (g BoardGraph) HasAnswerEvidence() bool {
	for _, node := range g.Nodes {
		if node.Label != "" || node.ComponentID != "" {
			return true
		}
	}
	for _, edge := range g.Edges {
		if edge.FromAlias != "" && edge.ToAlias != "" {
			return true
		}
	}
	return false
}

func truncateRunes(value string, max int) string {
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	return string([]rune(value)[:max])
}
