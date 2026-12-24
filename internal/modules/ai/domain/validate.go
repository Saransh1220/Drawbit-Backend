package domain

import (
	"encoding/json"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

var (
	allowedSketchTypes = map[string]bool{
		"rectangle":         true,
		"diamond":           true,
		"ellipse":           true,
		"line":              true,
		"arrow":             true,
		"freedraw":          true,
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
	}
	allowedStrokeStyles = map[string]bool{
		"solid":  true,
		"dashed": true,
		"dotted": true,
	}
	allowedFillStyles = map[string]bool{
		"solid":  true,
		"sketch": true,
	}
	allowedNodeTypes = map[string]bool{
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
		"image":             true,
	}
	hexColorPattern      = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)
	mermaidHeaderPattern = regexp.MustCompile(`(?i)^(flowchart(\s+(TD|TB|BT|LR|RL))?|graph(\s+(TD|TB|BT|LR|RL))?|sequenceDiagram|erDiagram|classDiagram|stateDiagram(-v2)?)\s*;?$`)
	mermaidEdgePattern   = regexp.MustCompile(`-->|---|-\.->|-\.-|==>|===|->>|-->>|->|-->|~~>`)
	mermaidNodeIDPattern = regexp.MustCompile(`^([A-Za-z0-9_:-]+)[\[\(\{>/\\]`)
	htmlTagPattern       = regexp.MustCompile(`(?i)<\s*/?\s*(script|iframe|object|embed|svg|img|style|link|meta|form|input|a|div|span|body|html)\b`)
	eventAttrPattern     = regexp.MustCompile(`(?i)\bon[a-z]+\s*=`)
	unsafeSchemePattern  = regexp.MustCompile(`(?i)\b(javascript|vbscript|data)\s*:`)
	externalURLPattern   = regexp.MustCompile(`(?i)\bhttps?://`)
	markdownImgPattern   = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	mermaidUnsafeLine    = regexp.MustCompile(`(?i)^\s*(click|href|linkstyle|%%\{|classdef\s+.*url\(|style\s+.*url\()`)
	mermaidCSSURLPattern = regexp.MustCompile(`(?i)url\s*\(`)
)

// ValidateRequest normalizes and strictly validates an incoming GenerateRequest.
func ValidateRequest(req GenerateRequest) (GenerateRequest, error) {
	if _, err := uuid.Parse(strings.TrimSpace(req.RequestID)); err != nil {
		return GenerateRequest{}, ErrInvalidRequest("requestId must be a valid UUID.")
	}
	req.RequestID = strings.ToLower(strings.TrimSpace(req.RequestID))

	switch req.Mode {
	case ModeDiagram, ModeSketch, ModeNodeDocs, ModeNib:
	default:
		return GenerateRequest{}, ErrInvalidRequest("mode must be diagram, sketch, node_docs, or nib.")
	}

	if req.Mode != ModeNib && HasNibOnlyFields(req) {
		return GenerateRequest{}, ErrInvalidRequest("Nib-only fields are not allowed for this mode.")
	}

	req.Prompt = strings.TrimSpace(req.Prompt)
	if req.Mode == ModeDiagram || req.Mode == ModeSketch || req.Mode == ModeNib {
		if req.Prompt == "" {
			return GenerateRequest{}, ErrInvalidRequest("prompt is required for this mode.")
		}
	}
	if len(req.Prompt) > MaxPromptBytes || utf8.RuneCountInString(req.Prompt) > MaxPromptRunes {
		return GenerateRequest{}, ErrInvalidRequest("prompt exceeds the maximum allowed length.")
	}

	if req.Theme == "" {
		req.Theme = ThemeDark
	} else if req.Theme != ThemeLight && req.Theme != ThemeDark {
		return GenerateRequest{}, ErrInvalidRequest("theme must be light or dark.")
	}

	if req.Context != nil {
		if req.Context.ElementCount < 0 || req.Context.ElementCount > MaxContextCount {
			return GenerateRequest{}, ErrInvalidRequest("context.elementCount is out of range.")
		}
		if req.Context.NotesCount < 0 || req.Context.NotesCount > MaxNotesCount {
			return GenerateRequest{}, ErrInvalidRequest("context.notesCount is out of range.")
		}
	}

	if req.Mode == ModeNib {
		return validateNibRequest(req)
	}
	if req.Mode == ModeNodeDocs || ((req.Mode == ModeSketch || req.Mode == ModeDiagram) && len(req.SelectedNodeIDs) > 0) {
		return validateNodeDocsRequest(req)
	}
	// Requests without selections omit graph context from their fingerprints.
	req.SelectedNodeIDs = nil
	req.Nodes = nil
	req.Edges = nil
	return req, nil
}

func validateNodeDocsRequest(req GenerateRequest) (GenerateRequest, error) {
	if len(req.SelectedNodeIDs) == 0 || len(req.SelectedNodeIDs) > MaxSelectedNodes {
		return GenerateRequest{}, ErrInvalidRequest("selectedNodeIds must contain between 1 and 25 node IDs.")
	}
	if len(req.Nodes) == 0 || len(req.Nodes) > MaxContextNodes {
		return GenerateRequest{}, ErrInvalidRequest("nodes must contain between 1 and 75 items.")
	}
	if len(req.Edges) > MaxContextEdges {
		return GenerateRequest{}, ErrInvalidRequest("edges must contain at most 150 items.")
	}

	nodeSet := make(map[string]bool, len(req.Nodes))
	cleanNodes := make([]NodeInput, 0, len(req.Nodes))
	for _, n := range req.Nodes {
		id := strings.TrimSpace(n.ID)
		label := strings.TrimSpace(n.Label)
		nodeType := strings.TrimSpace(n.Type)
		if id == "" || len(id) > MaxNodeIDLength || nodeSet[id] {
			return GenerateRequest{}, ErrInvalidRequest("Each node must have a unique, bounded id.")
		}
		if utf8.RuneCountInString(label) > MaxNodeLabelRunes {
			return GenerateRequest{}, ErrInvalidRequest("A node label exceeds the maximum length.")
		}
		if len(nodeType) > MaxNodeTypeLength || !allowedNodeTypes[nodeType] {
			return GenerateRequest{}, ErrInvalidRequest("A node has an unsupported type.")
		}
		nodeSet[id] = true
		cleanNodes = append(cleanNodes, NodeInput{ID: id, Label: label, Type: nodeType})
	}

	selectedSet := make(map[string]bool, len(req.SelectedNodeIDs))
	cleanSelected := make([]string, 0, len(req.SelectedNodeIDs))
	for _, rawID := range req.SelectedNodeIDs {
		id := strings.TrimSpace(rawID)
		if id == "" || len(id) > MaxNodeIDLength || selectedSet[id] || !nodeSet[id] {
			return GenerateRequest{}, ErrInvalidRequest("Each selectedNodeId must be unique and present in nodes.")
		}
		selectedSet[id] = true
		cleanSelected = append(cleanSelected, id)
	}

	cleanEdges := make([]EdgeInput, 0, len(req.Edges))
	for _, e := range req.Edges {
		fromID := strings.TrimSpace(e.FromID)
		toID := strings.TrimSpace(e.ToID)
		label := strings.TrimSpace(e.Label)
		if fromID == "" || toID == "" || !nodeSet[fromID] || !nodeSet[toID] {
			return GenerateRequest{}, ErrInvalidRequest("Each edge must reference valid node IDs.")
		}
		if utf8.RuneCountInString(label) > MaxEdgeLabelRunes {
			return GenerateRequest{}, ErrInvalidRequest("An edge label exceeds the maximum length.")
		}
		cleanEdges = append(cleanEdges, EdgeInput{FromID: fromID, ToID: toID, Label: label})
	}

	req.SelectedNodeIDs = cleanSelected
	req.Nodes = cleanNodes
	req.Edges = cleanEdges
	if req.Prompt == "" {
		req.Prompt = "Explain selected nodes with per-node docs."
	}
	return req, nil
}

// ValidateAndBuildResponse parses untrusted JSON content from a provider and
// enforces every mode-specific schema, bound, and safety rule.
func ValidateAndBuildResponse(req GenerateRequest, rawContent string) (GenerateResponse, error) {
	trimmed := strings.TrimSpace(rawContent)
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") || !strings.HasSuffix(trimmed, "}") {
		return GenerateResponse{}, ErrProviderInvalidOutput("The AI provider returned an invalid JSON payload.")
	}

	switch req.Mode {
	case ModeDiagram:
		return validateDiagramOutput(req.RequestID, trimmed)
	case ModeSketch:
		return validateSketchOutput(req.RequestID, trimmed)
	case ModeNodeDocs:
		return validateNodeDocsOutput(req.RequestID, req.SelectedNodeIDs, trimmed)
	default:
		return GenerateResponse{}, ErrInvalidRequest("Unsupported AI mode.")
	}
}

func validateDiagramOutput(requestID, raw string) (GenerateResponse, error) {
	var parsed struct {
		Mermaid  string `json:"mermaid"`
		Markdown string `json:"markdown"`
		Answer   string `json:"answer"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return GenerateResponse{}, ErrProviderInvalidOutput("The AI diagram output could not be decoded.")
	}
	mermaid, err := ValidateMermaid(parsed.Mermaid)
	if err != nil {
		return GenerateResponse{}, err
	}
	markdown := strings.TrimSpace(parsed.Markdown)
	if markdown != "" {
		markdown, err = ValidateMarkdown(markdown)
		if err != nil {
			return GenerateResponse{}, err
		}
	}
	answer, err := ValidateAnswer(parsed.Answer)
	if err != nil {
		return GenerateResponse{}, err
	}
	return GenerateResponse{
		RequestID: requestID,
		Mermaid:   mermaid,
		Markdown:  markdown,
		Answer:    answer,
	}, nil
}

func validateSketchOutput(requestID, raw string) (GenerateResponse, error) {
	var parsed struct {
		Answer string `json:"answer"`
		Sketch struct {
			Elements []SketchElement `json:"elements"`
		} `json:"sketch"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return GenerateResponse{}, ErrProviderInvalidOutput("The AI sketch output could not be decoded.")
	}
	elements, err := ValidateSketch(parsed.Sketch.Elements)
	if err != nil {
		return GenerateResponse{}, err
	}
	answer, err := ValidateAnswer(parsed.Answer)
	if err != nil {
		return GenerateResponse{}, err
	}
	return GenerateResponse{
		RequestID: requestID,
		Answer:    answer,
		Sketch:    &SketchPayload{Elements: elements},
	}, nil
}

func validateNodeDocsOutput(requestID string, selectedIDs []string, raw string) (GenerateResponse, error) {
	var parsed struct {
		NodeDocs []NodeDoc `json:"nodeDocs"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return GenerateResponse{}, ErrProviderInvalidOutput("The AI node documentation output could not be decoded.")
	}
	if len(parsed.NodeDocs) == 0 || len(parsed.NodeDocs) > MaxNodeDocsCount {
		return GenerateResponse{}, ErrProviderInvalidOutput("The AI returned an invalid number of node docs.")
	}
	allowed := make(map[string]bool, len(selectedIDs))
	for _, id := range selectedIDs {
		allowed[id] = true
	}
	seen := make(map[string]bool, len(parsed.NodeDocs))
	out := make([]NodeDoc, 0, len(parsed.NodeDocs))
	for _, doc := range parsed.NodeDocs {
		nodeID := strings.TrimSpace(doc.NodeID)
		if !allowed[nodeID] || seen[nodeID] {
			return GenerateResponse{}, ErrProviderInvalidOutput("The AI returned documentation for an unexpected or duplicate node.")
		}
		md, err := ValidateMarkdown(doc.Markdown)
		if err != nil || md == "" {
			return GenerateResponse{}, ErrProviderInvalidOutput("The AI returned invalid node documentation markdown.")
		}
		seen[nodeID] = true
		out = append(out, NodeDoc{NodeID: nodeID, Markdown: md})
	}
	return GenerateResponse{
		RequestID: requestID,
		NodeDocs:  out,
	}, nil
}

// ValidateMermaid enforces a conservative, safe Mermaid subset compatible with Drawbit's converter.
func ValidateMermaid(source string) (string, error) {
	trimmed := strings.TrimSpace(source)
	if !strings.Contains(trimmed, "\n") && strings.Contains(trimmed, `\n`) {
		trimmed = strings.ReplaceAll(trimmed, `\r\n`, "\n")
		trimmed = strings.ReplaceAll(trimmed, `\n`, "\n")
		trimmed = strings.TrimSpace(trimmed)
	}
	if trimmed == "" || len(trimmed) > MaxMermaidBytes {
		return "", ErrProviderInvalidOutput("The AI returned an empty or oversized Mermaid diagram.")
	}
	if strings.Contains(trimmed, "```") {
		return "", ErrProviderInvalidOutput("The AI returned disallowed markdown fences inside Mermaid output.")
	}
	if htmlTagPattern.MatchString(trimmed) || eventAttrPattern.MatchString(trimmed) ||
		unsafeSchemePattern.MatchString(trimmed) || externalURLPattern.MatchString(trimmed) ||
		mermaidCSSURLPattern.MatchString(trimmed) {
		return "", ErrProviderInvalidOutput("The AI returned unsafe content in the Mermaid diagram.")
	}

	rawLines := strings.Split(trimmed, "\n")
	if len(rawLines) > MaxMermaidLines {
		return "", ErrProviderInvalidOutput("The AI Mermaid diagram exceeds the line limit.")
	}
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		l := strings.TrimSpace(line)
		if l == "" {
			continue
		}
		if mermaidUnsafeLine.MatchString(l) || strings.HasPrefix(l, "%%") {
			return "", ErrProviderInvalidOutput("The AI Mermaid diagram contains unsupported directives.")
		}
		lines = append(lines, l)
	}
	if len(lines) < 2 || !mermaidHeaderPattern.MatchString(lines[0]) {
		return "", ErrProviderInvalidOutput("The AI Mermaid diagram must start with flowchart, graph, sequenceDiagram, erDiagram, classDiagram, or stateDiagram.")
	}
	// Strip optional trailing semicolon from header for maximum converter compatibility.
	lines[0] = strings.TrimSpace(strings.TrimSuffix(lines[0], ";"))

	nodeSet := make(map[string]bool)
	edgeCount := 0
	for _, line := range lines[1:] {
		if mermaidEdgePattern.MatchString(line) {
			edgeCount += len(mermaidEdgePattern.FindAllString(line, -1))
		}
		if m := mermaidNodeIDPattern.FindStringSubmatch(line); len(m) == 2 {
			nodeSet[m[1]] = true
		}
	}
	if edgeCount > MaxMermaidEdges || len(nodeSet) > MaxMermaidNodes {
		return "", ErrProviderInvalidOutput("The AI Mermaid diagram exceeds node or edge limits.")
	}
	return strings.Join(lines, "\n"), nil
}

// ValidateSketch strictly bounds every element type, number, color, and text field.
func ValidateSketch(raw []SketchElement) ([]SketchElement, error) {
	if len(raw) == 0 || len(raw) > MaxSketchElements {
		return nil, ErrProviderInvalidOutput("The AI returned an empty or oversized sketch.")
	}
	out := make([]SketchElement, 0, len(raw))
	for _, el := range raw {
		el.Type = strings.TrimSpace(el.Type)
		if !allowedSketchTypes[el.Type] {
			return nil, ErrProviderInvalidOutput("The AI sketch contained an unsupported element type.")
		}
		if !validCoord(el.X1) || !validCoord(el.Y1) || !validCoord(el.X2) || !validCoord(el.Y2) {
			return nil, ErrProviderInvalidOutput("The AI sketch contained out-of-range coordinates.")
		}
		if len(el.Points) > MaxSketchPoints {
			return nil, ErrProviderInvalidOutput("The AI sketch element exceeded the point limit.")
		}
		if len(el.Points) > 0 {
			cleanPts := make([]SketchPoint, len(el.Points))
			for i, pt := range el.Points {
				if !validCoord(pt.X) || !validCoord(pt.Y) {
					return nil, ErrProviderInvalidOutput("The AI sketch contained invalid point coordinates.")
				}
				if pt.T != nil && !validRange(*pt.T, 0, 1e9) {
					pt.T = nil
				}
				cleanPts[i] = pt
			}
			el.Points = cleanPts
		}
		if el.Curve != nil {
			if !validCoord(el.Curve.X) || !validCoord(el.Curve.Y) {
				return nil, ErrProviderInvalidOutput("The AI sketch contained an invalid curve coordinate.")
			}
			el.Curve.T = nil
		}
		if utf8.RuneCountInString(el.Text) > MaxSketchTextRunes {
			return nil, ErrProviderInvalidOutput("The AI sketch text exceeded the maximum length.")
		}
		if utf8.RuneCountInString(el.ArrowLabel) > MaxEdgeLabelRunes {
			return nil, ErrProviderInvalidOutput("The AI sketch arrow label exceeded the maximum length.")
		}
		if utf8.RuneCountInString(el.FontFamily) > MaxSketchFontRunes || strings.ContainsAny(el.FontFamily, "<>;{}") {
			el.FontFamily = ""
		}
		el.StrokeColor = sanitizeColor(el.StrokeColor)
		el.BackgroundColor = sanitizeColor(el.BackgroundColor)
		if el.StrokeStyle != "" && !allowedStrokeStyles[el.StrokeStyle] {
			el.StrokeStyle = "solid"
		}
		if el.FillStyle != "" && !allowedFillStyles[el.FillStyle] {
			el.FillStyle = "sketch"
		}
		el.FontSize = clampOpt(el.FontSize, 8, 128)
		el.StrokeWidth = clampOpt(el.StrokeWidth, 0, 32)
		el.StrokeOpacity = clampOpt(el.StrokeOpacity, 0, 1)
		el.CornerRadius = clampOpt(el.CornerRadius, 0, 200)
		el.FillSketchiness = clampOpt(el.FillSketchiness, 0, 2)
		el.FillOpacity = clampOpt(el.FillOpacity, 0, 1)
		el.Roughness = clampOpt(el.Roughness, 0, 5)
		out = append(out, el)
	}
	return out, nil
}

// ValidateMarkdown rejects active HTML, unsafe URI schemes, and external image resource loads.
func ValidateMarkdown(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) > MaxMarkdownBytes {
		return "", ErrProviderInvalidOutput("The AI markdown output exceeded the maximum length.")
	}
	if htmlTagPattern.MatchString(trimmed) || eventAttrPattern.MatchString(trimmed) ||
		unsafeSchemePattern.MatchString(trimmed) || markdownImgPattern.MatchString(trimmed) {
		return "", ErrProviderInvalidOutput("The AI markdown output contained unsafe content.")
	}
	return trimmed, nil
}

func ValidateAnswer(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) > MaxAnswerBytes {
		return "", ErrProviderInvalidOutput("The AI answer exceeded the maximum length.")
	}
	if htmlTagPattern.MatchString(trimmed) || eventAttrPattern.MatchString(trimmed) || unsafeSchemePattern.MatchString(trimmed) {
		return "", ErrProviderInvalidOutput("The AI answer contained unsafe content.")
	}
	return trimmed, nil
}

func validCoord(v float64) bool {
	return validRange(v, -MaxSketchCoord, MaxSketchCoord)
}

func validRange(v, minVal, maxVal float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= minVal && v <= maxVal
}

func sanitizeColor(raw string) string {
	c := strings.TrimSpace(raw)
	if c == "" {
		return ""
	}
	if strings.EqualFold(c, "transparent") {
		return "transparent"
	}
	if hexColorPattern.MatchString(c) {
		return c
	}
	return ""
}

func clampOpt(val *float64, minVal, maxVal float64) *float64 {
	if val == nil || math.IsNaN(*val) || math.IsInf(*val, 0) {
		return nil
	}
	v := *val
	if v < minVal {
		v = minVal
	}
	if v > maxVal {
		v = maxVal
	}
	return &v
}
