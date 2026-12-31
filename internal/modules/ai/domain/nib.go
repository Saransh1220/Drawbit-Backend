package domain

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	nibHexColorPattern    = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	nibComponentIDPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
)

const (
	ModeNib Mode = "nib"

	NibProtocolVersion = 1

	NibScopeSelection = "selection"
	NibScopeCanvas    = "canvas"
	NibIntentExplain  = "explain"
	NibIntentEdit     = "edit"

	MaxNibSteps              = 80
	MaxNibOps                = 48
	MaxNibHistoryTurns       = 6
	MaxNibHistoryRunes       = 4000
	MaxNibNotes              = 3
	MaxNibAvailableNotes     = 10
	MaxNibNotesRunes         = 4000
	MaxNibNoteTitleRunes     = 120
	MaxNibClarifyRunes       = 320
	MaxNibClarifyOptions     = 4
	MaxNibClarifyOptRunes    = 80
	MaxNibToolCalls          = 8
	MaxNibSections           = 24
	MaxNibSectionRunes       = 80
	MaxNibReasonRunes        = 120
	MaxNibExplainRunes       = 1200
	MaxNibCoverageRunes      = 240
	MaxNibAliasLength        = 64
	MaxNibNodeLabelRunes     = 64
	MaxNibEdgeLabelRunes     = 40
	MaxNibTitleRunes         = 80
	MaxNibSubtitleRunes      = 180
	MaxNibNoteBodyRunes      = 8000
	MaxNibFocusMarkdownRunes = 900
)

type NibContextMeta struct {
	OmittedNodes int      `json:"omittedNodes,omitempty"`
	OmittedEdges int      `json:"omittedEdges,omitempty"`
	Sections     []string `json:"sections,omitempty"`
}

type NibNoteInput struct {
	Title string `json:"title,omitempty"`
	Text  string `json:"text"`
}

// NibNoteMeta exposes only note identifiers and titles (never bodies) so Nib can
// ask before reading an unattached note.
type NibNoteMeta struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type NibClarification struct {
	Question string   `json:"question"`
	Options  []string `json:"options,omitempty"`
}

type NibHistoryTurn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type NibStep struct {
	Kind        string   `json:"kind"`
	Target      string   `json:"target,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	Text        string   `json:"text,omitempty"`
	Refs        []string `json:"refs,omitempty"`
	ID          string   `json:"id,omitempty"`
	Label       string   `json:"label,omitempty"`
	FillColor   string   `json:"fillColor,omitempty"`
	StrokeColor string   `json:"strokeColor,omitempty"`
	TextColor   string   `json:"textColor,omitempty"`
	NodeKind    string   `json:"nodeKind,omitempty"`
	Tone        string   `json:"tone,omitempty"`
	Lane        string   `json:"lane,omitempty"`
	ComponentID string   `json:"componentId,omitempty"`
	Role        string   `json:"role,omitempty"`
	From        string   `json:"from,omitempty"`
	To          string   `json:"to,omitempty"`
	Near        string   `json:"near,omitempty"`
	Direction   string   `json:"direction,omitempty"`
	Title       string   `json:"title,omitempty"`
	Markdown    string   `json:"markdown,omitempty"`
}

type NibOperation struct {
	Kind        string `json:"kind"`
	ID          string `json:"id,omitempty"`
	Target      string `json:"target,omitempty"`
	Label       string `json:"label,omitempty"`
	FillColor   string `json:"fillColor,omitempty"`
	StrokeColor string `json:"strokeColor,omitempty"`
	TextColor   string `json:"textColor,omitempty"`
	NodeKind    string `json:"nodeKind,omitempty"`
	Tone        string `json:"tone,omitempty"`
	Lane        string `json:"lane,omitempty"`
	ComponentID string `json:"componentId,omitempty"`
	Role        string `json:"role,omitempty"`
	From        string `json:"from"`
	To          string `json:"to"`
	Near        string `json:"near"`
	Direction   string `json:"direction,omitempty"`
	Title       string `json:"title,omitempty"`
	Markdown    string `json:"markdown,omitempty"`
}

type NibSuggestedNote struct {
	Title    string `json:"title"`
	Markdown string `json:"markdown"`
}

type NibResult struct {
	Version           int                           `json:"version"`
	Title             string                        `json:"title,omitempty"`
	Subtitle          string                        `json:"subtitle,omitempty"`
	Mermaid           string                        `json:"mermaid,omitempty"`
	Steps             []NibStep                     `json:"steps"`
	Answer            string                        `json:"answer"`
	Coverage          string                        `json:"coverage,omitempty"`
	Ops               []NibOperation                `json:"ops"`
	Playground        *PlaygroundBlueprint          `json:"playground,omitempty"`
	PlaygroundGraph   *ProposePlaygroundResult      `json:"playgroundGraph,omitempty"`
	PlaygroundMapping *MapPlaygroundSelectionResult `json:"playgroundMapping,omitempty"`
	PlaygroundPatch   *ProposePlaygroundPatchResult `json:"playgroundPatch,omitempty"`
	SuggestedNote     *NibSuggestedNote             `json:"suggestedNote,omitempty"`
	Clarification     *NibClarification             `json:"clarification,omitempty"`
}

type NibFocusWire struct {
	Target   string `json:"target"`
	Reason   string `json:"reason,omitempty"`
	Markdown string `json:"markdown,omitempty"`
}

type NibNodeWire struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	NodeKind    string `json:"nodeKind,omitempty"`
	Tone        string `json:"tone,omitempty"`
	Lane        string `json:"lane,omitempty"`
	ComponentID string `json:"componentId,omitempty"`
}

type NibEdgeWire struct {
	ID    string `json:"id"`
	From  string `json:"from"`
	To    string `json:"to"`
	Label string `json:"label,omitempty"`
	Role  string `json:"role,omitempty"`
}

type NibEditWire struct {
	Target string `json:"target"`
	Label  string `json:"label"`
}

type NibStyleWire struct {
	Target      string `json:"target"`
	FillColor   string `json:"fillColor,omitempty"`
	StrokeColor string `json:"strokeColor,omitempty"`
	TextColor   string `json:"textColor,omitempty"`
}

type NibMoveWire struct {
	Target    string `json:"target"`
	Near      string `json:"near"`
	Direction string `json:"direction"`
}

type NibRewireWire struct {
	Target string `json:"target"`
	From   string `json:"from"`
	To     string `json:"to"`
}

func HasNibOnlyFields(req GenerateRequest) bool {
	return req.NibVersion != 0 ||
		req.NibScope != "" ||
		req.NibIntent != "" ||
		req.NibContext != nil ||
		req.PlaygroundEdit != nil ||
		len(req.NibHistory) > 0 ||
		len(req.NibNotes) > 0 ||
		len(req.NibAvailableNotes) > 0 ||
		req.CanvasID != ""
}

func validateNibRequest(req GenerateRequest) (GenerateRequest, error) {
	if req.NibVersion != NibProtocolVersion {
		return GenerateRequest{}, ErrInvalidRequest("nibVersion must be 1 for Nib mode.")
	}
	if req.NibScope != NibScopeSelection && req.NibScope != NibScopeCanvas {
		return GenerateRequest{}, ErrInvalidRequest("nibScope must be selection or canvas.")
	}
	if req.NibIntent != "" && req.NibIntent != NibIntentExplain && req.NibIntent != NibIntentEdit && req.NibIntent != NibIntentPlayground {
		return GenerateRequest{}, ErrInvalidRequest("Nib intent must be explain, edit, or playground.")
	}
	if req.Prompt == "" {
		return GenerateRequest{}, ErrInvalidRequest("prompt is required for Nib mode.")
	}
	if req.SelectionEdit || req.DetailedNote {
		return GenerateRequest{}, ErrInvalidRequest("selectionEdit and detailedNote are not valid in Nib mode.")
	}
	if len(req.CanvasID) > MaxNodeIDLength {
		return GenerateRequest{}, ErrInvalidRequest("canvasId exceeds the maximum length.")
	}
	req.CanvasID = strings.TrimSpace(req.CanvasID)
	if req.PlaygroundEdit != nil {
		if err := validatePlaygroundEdit(req); err != nil {
			return GenerateRequest{}, err
		}
	}

	if len(req.Nodes) > MaxContextNodes {
		return GenerateRequest{}, ErrInvalidRequest("nodes must contain at most 75 items.")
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
		if id == "" || len(id) > MaxNibAliasLength || nodeSet[id] {
			return GenerateRequest{}, ErrInvalidRequest("Each node must have a unique, bounded alias.")
		}
		if utf8.RuneCountInString(label) > MaxNodeLabelRunes {
			return GenerateRequest{}, ErrInvalidRequest("A node label exceeds the maximum length.")
		}
		if len(nodeType) > MaxNodeTypeLength || !allowedNodeTypes[nodeType] {
			return GenerateRequest{}, ErrInvalidRequest("A node has an unsupported type.")
		}
		nodeSet[id] = true
		cleanNodes = append(cleanNodes, NodeInput{ID: id, Label: label, Type: nodeType, Locked: n.Locked})
	}

	selectedSet := make(map[string]bool, len(req.SelectedNodeIDs))
	cleanSelected := make([]string, 0, len(req.SelectedNodeIDs))
	if req.NibScope == NibScopeSelection && (len(req.SelectedNodeIDs) == 0 || len(req.SelectedNodeIDs) > MaxSelectedNodes) {
		return GenerateRequest{}, ErrInvalidRequest("selectedNodeIds must contain between 1 and 25 aliases in selection scope.")
	}
	if len(req.SelectedNodeIDs) > MaxSelectedNodes {
		return GenerateRequest{}, ErrInvalidRequest("selectedNodeIds must contain at most 25 aliases.")
	}
	for _, rawID := range req.SelectedNodeIDs {
		id := strings.TrimSpace(rawID)
		if id == "" || len(id) > MaxNibAliasLength || selectedSet[id] || !nodeSet[id] {
			return GenerateRequest{}, ErrInvalidRequest("Each selectedNodeId must be unique and present in nodes.")
		}
		selectedSet[id] = true
		cleanSelected = append(cleanSelected, id)
	}

	cleanEdges := make([]EdgeInput, 0, len(req.Edges))
	edgeSet := make(map[string]bool, len(req.Edges))
	for _, e := range req.Edges {
		id := strings.TrimSpace(e.ID)
		fromID := strings.TrimSpace(e.FromID)
		toID := strings.TrimSpace(e.ToID)
		label := strings.TrimSpace(e.Label)
		if (fromID == "" && toID == "") || (fromID != "" && !nodeSet[fromID]) || (toID != "" && !nodeSet[toID]) {
			return GenerateRequest{}, ErrInvalidRequest("Each edge must reference valid node aliases.")
		}
		if utf8.RuneCountInString(label) > MaxEdgeLabelRunes {
			return GenerateRequest{}, ErrInvalidRequest("An edge label exceeds the maximum length.")
		}
		if id != "" && (len(id) > MaxNibAliasLength || edgeSet[id] || nodeSet[id]) {
			return GenerateRequest{}, ErrInvalidRequest("Each connection must have a unique alias.")
		}
		edgeSet[id] = true
		cleanEdges = append(cleanEdges, EdgeInput{ID: id, FromID: fromID, ToID: toID, Label: label})
	}

	if req.NibContext != nil {
		if req.NibContext.OmittedNodes < 0 || req.NibContext.OmittedNodes > MaxContextCount ||
			req.NibContext.OmittedEdges < 0 || req.NibContext.OmittedEdges > MaxContextCount {
			return GenerateRequest{}, ErrInvalidRequest("nibContext omitted counts are out of range.")
		}
		if len(req.NibContext.Sections) > MaxNibSections {
			return GenerateRequest{}, ErrInvalidRequest("nibContext.sections exceeds the maximum count.")
		}
		cleanSections := make([]string, 0, len(req.NibContext.Sections))
		for _, section := range req.NibContext.Sections {
			s := strings.TrimSpace(section)
			if s == "" {
				continue
			}
			if utf8.RuneCountInString(s) > MaxNibSectionRunes {
				return GenerateRequest{}, ErrInvalidRequest("A section name exceeds the maximum length.")
			}
			cleanSections = append(cleanSections, s)
		}
		req.NibContext = &NibContextMeta{
			OmittedNodes: req.NibContext.OmittedNodes,
			OmittedEdges: req.NibContext.OmittedEdges,
			Sections:     cleanSections,
		}
	}

	if len(req.NibNotes) > MaxNibNotes {
		return GenerateRequest{}, ErrInvalidRequest("nibNotes may contain at most 3 notes.")
	}
	notesRunes := 0
	cleanNotes := make([]NibNoteInput, 0, len(req.NibNotes))
	for _, n := range req.NibNotes {
		title := strings.TrimSpace(n.Title)
		text := strings.TrimSpace(n.Text)
		if text == "" {
			continue
		}
		if utf8.RuneCountInString(title) > MaxNibNoteTitleRunes {
			return GenerateRequest{}, ErrInvalidRequest("A note title exceeds the maximum length.")
		}
		notesRunes += utf8.RuneCountInString(text)
		if notesRunes > MaxNibNotesRunes {
			return GenerateRequest{}, ErrInvalidRequest("Selected notes exceed the maximum combined length.")
		}
		cleanNotes = append(cleanNotes, NibNoteInput{Title: title, Text: text})
	}

	if len(req.NibHistory) > MaxNibHistoryTurns {
		return GenerateRequest{}, ErrInvalidRequest("nibHistory may contain at most 6 turns.")
	}
	historyRunes := 0
	cleanHistory := make([]NibHistoryTurn, 0, len(req.NibHistory))
	for _, h := range req.NibHistory {
		if h.Role != "user" && h.Role != "assistant" {
			return GenerateRequest{}, ErrInvalidRequest("nibHistory role must be user or assistant.")
		}
		text := strings.TrimSpace(h.Text)
		if text == "" {
			continue
		}
		historyRunes += utf8.RuneCountInString(text)
		if historyRunes > MaxNibHistoryRunes {
			return GenerateRequest{}, ErrInvalidRequest("nibHistory exceeds the maximum combined length.")
		}
		cleanHistory = append(cleanHistory, NibHistoryTurn{Role: h.Role, Text: text})
	}

	if len(req.NibAvailableNotes) > MaxNibAvailableNotes {
		return GenerateRequest{}, ErrInvalidRequest("nibAvailableNotes may contain at most 10 items.")
	}
	cleanAvailableNotes := make([]NibNoteMeta, 0, len(req.NibAvailableNotes))
	seenAvail := make(map[string]bool, len(req.NibAvailableNotes))
	for _, n := range req.NibAvailableNotes {
		id := strings.TrimSpace(n.ID)
		title := strings.TrimSpace(n.Title)
		if id == "" || len(id) > MaxNodeIDLength || seenAvail[id] {
			continue
		}
		if utf8.RuneCountInString(title) > MaxNibNoteTitleRunes {
			title = string([]rune(title)[:MaxNibNoteTitleRunes])
		}
		if hasUnsafeText(title) || strings.ContainsAny(title, "<>\r\n\t") {
			continue
		}
		seenAvail[id] = true
		cleanAvailableNotes = append(cleanAvailableNotes, NibNoteMeta{ID: id, Title: title})
	}

	req.Nodes = cleanNodes
	req.Edges = cleanEdges
	req.SelectedNodeIDs = cleanSelected
	req.NibNotes = cleanNotes
	req.NibAvailableNotes = cleanAvailableNotes
	req.NibHistory = cleanHistory
	return req, nil
}

// NibAliasState tracks known existing and proposed aliases while validating steps in order.
type NibAliasState struct {
	Existing       map[string]bool
	ExistingLabels map[string]string
	Proposed       map[string]bool
	EdgeIDs        map[string]bool
	ExistingEdges  map[string]bool
	Movable        map[string]bool
	Mutated        map[string]bool
	OpCount        int
}

func NewNibAliasState(req GenerateRequest) *NibAliasState {
	existing := make(map[string]bool, len(req.Nodes))
	existingLabels := make(map[string]string, len(req.Nodes))
	movable := make(map[string]bool, len(req.Nodes))
	for _, n := range req.Nodes {
		existing[n.ID] = true
		existingLabels[n.ID] = strings.TrimSpace(n.Label)
		movable[n.ID] = n.Type != "frame" && !n.Locked
	}
	existingEdges := make(map[string]bool, len(req.Edges))
	for _, e := range req.Edges {
		if e.ID != "" {
			existingEdges[e.ID] = true
		}
	}
	return &NibAliasState{
		Existing:       existing,
		ExistingLabels: existingLabels,
		Proposed:       make(map[string]bool),
		EdgeIDs:        make(map[string]bool),
		ExistingEdges:  existingEdges,
		Movable:        movable,
		Mutated:        make(map[string]bool),
	}
}

func (s *NibAliasState) IsKnownAlias(id string) bool {
	return s.Existing[id] || s.Proposed[id]
}

func ValidateNibStep(raw NibStep, state *NibAliasState) (NibStep, *NibOperation, error) {
	invalid := func(msg string) (NibStep, *NibOperation, error) {
		return NibStep{}, nil, ErrProviderInvalidOutput(msg)
	}
	kind := strings.TrimSpace(raw.Kind)
	switch kind {
	case "focus":
		target := strings.TrimSpace(raw.Target)
		if target == "" || !state.IsKnownAlias(target) {
			// Skip decorative focus targets that do not match an existing or previously proposed alias.
			return NibStep{}, nil, nil
		}
		reason := strings.TrimSpace(raw.Reason)
		if utf8.RuneCountInString(reason) > MaxNibReasonRunes || hasUnsafeText(reason) {
			reason = ""
		}
		markdown := ""
		if utf8.RuneCountInString(raw.Markdown) <= MaxNibFocusMarkdownRunes {
			markdown, _ = ValidateMarkdown(raw.Markdown)
		}
		return NibStep{Kind: "focus", Target: target, Reason: reason, Markdown: markdown}, nil, nil

	case "explain":
		text := strings.TrimSpace(raw.Text)
		if text == "" || utf8.RuneCountInString(text) > MaxNibExplainRunes {
			return invalid("Nib returned an empty or oversized explanation step.")
		}
		if hasUnsafeText(text) {
			return invalid("Nib returned unsafe content in an explanation step.")
		}
		var refs []string
		seen := make(map[string]bool)
		for _, r := range raw.Refs {
			ref := strings.TrimSpace(r)
			if state.IsKnownAlias(ref) && !seen[ref] {
				seen[ref] = true
				refs = append(refs, ref)
			}
		}
		return NibStep{Kind: "explain", Text: text, Refs: refs}, nil, nil

	case "node":
		if state.OpCount >= MaxNibOps {
			return invalid("Nib returned too many proposed changes.")
		}
		id := strings.TrimSpace(raw.ID)
		if id == "" || len(id) > MaxNibAliasLength || state.Existing[id] || state.Proposed[id] {
			return invalid("Nib proposed a duplicate or invalid node alias.")
		}
		label := strings.TrimSpace(raw.Label)
		if label == "" || utf8.RuneCountInString(label) > MaxNibNodeLabelRunes || strings.ContainsAny(label, "<>\r\n\t") || hasUnsafeText(label) {
			return invalid("Nib proposed an invalid node label.")
		}
		nodeKind := strings.TrimSpace(raw.NodeKind)
		if nodeKind == "" {
			nodeKind = "step"
		}
		if nodeKind != "step" && nodeKind != "decision" && nodeKind != "terminal" {
			return invalid("Nib proposed an unsupported node kind.")
		}
		tone := normalizeNibTone(raw.Tone)
		lane := normalizeNibLane(raw.Lane)
		componentID := normalizeNibComponentID(raw.ComponentID)
		state.Proposed[id] = true
		state.OpCount++
		step := NibStep{Kind: "node", ID: id, Label: label, NodeKind: nodeKind, Tone: tone, Lane: lane, ComponentID: componentID}
		op := &NibOperation{Kind: "node", ID: id, Label: label, NodeKind: nodeKind, Tone: tone, Lane: lane, ComponentID: componentID}
		return step, op, nil

	case "edge":
		if state.OpCount >= MaxNibOps {
			return invalid("Nib returned too many proposed changes.")
		}
		id := strings.TrimSpace(raw.ID)
		if id == "" || len(id) > MaxNibAliasLength || state.EdgeIDs[id] || state.ExistingEdges[id] {
			return invalid("Nib proposed a duplicate or invalid edge alias.")
		}
		from := strings.TrimSpace(raw.From)
		to := strings.TrimSpace(raw.To)
		if from == "" || to == "" || from == to || !state.IsKnownAlias(from) || !state.IsKnownAlias(to) {
			return invalid("Nib proposed a connection referencing an unknown endpoint.")
		}
		label := strings.TrimSpace(raw.Label)
		if utf8.RuneCountInString(label) > MaxNibEdgeLabelRunes || strings.ContainsAny(label, "<>\r\n\t") || hasUnsafeText(label) {
			return invalid("Nib proposed an invalid connection label.")
		}
		role := normalizeNibRole(raw.Role)
		state.EdgeIDs[id] = true
		state.OpCount++
		step := NibStep{Kind: "edge", ID: id, From: from, To: to, Label: label, Role: role}
		op := &NibOperation{Kind: "edge", ID: id, From: from, To: to, Label: label, Role: role}
		return step, op, nil

	case "edit_label":
		if state.OpCount >= MaxNibOps {
			return invalid("Nib returned too many proposed changes.")
		}
		target := strings.TrimSpace(raw.Target)
		if target == "" || !state.Movable[target] {
			return invalid("Nib proposed a label edit for an unknown object.")
		}
		label := strings.TrimSpace(raw.Label)
		if label == "" || utf8.RuneCountInString(label) > MaxNodeLabelRunes || strings.ContainsAny(label, "<>") || hasUnsafeText(label) {
			return invalid("Nib proposed an invalid label edit.")
		}
		state.OpCount++
		step := NibStep{Kind: "edit_label", Target: target, Label: label}
		op := &NibOperation{Kind: "edit_label", Target: target, Label: label}
		return step, op, nil

	case "edit_style":
		if state.OpCount >= MaxNibOps {
			return invalid("Nib returned too many proposed changes.")
		}
		target := strings.TrimSpace(raw.Target)
		if target == "" || !state.Movable[target] {
			return invalid("Nib proposed a style edit for an unknown or locked object.")
		}
		styleKey := "style:" + target
		if state.Mutated[styleKey] {
			return invalid("Nib repeated a style edit on the same shape.")
		}
		fill, okFill := normalizeNibHexColor(raw.FillColor)
		stroke, okStroke := normalizeNibHexColor(raw.StrokeColor)
		textColor, okText := normalizeNibHexColor(raw.TextColor)
		if !okFill || !okStroke || !okText || (fill == "" && stroke == "" && textColor == "") {
			return invalid("Nib proposed an invalid color edit.")
		}
		state.Mutated[styleKey] = true
		state.OpCount++
		step := NibStep{Kind: "edit_style", Target: target, FillColor: fill, StrokeColor: stroke, TextColor: textColor}
		op := &NibOperation{Kind: "edit_style", Target: target, FillColor: fill, StrokeColor: stroke, TextColor: textColor}
		return step, op, nil

	case "move_node", "rewire_edge":
		target := strings.TrimSpace(raw.Target)
		if state.OpCount >= MaxNibOps {
			return invalid("Nib proposed too many changes for one turn. Try expanding a smaller section.")
		}
		if state.Mutated[target] {
			return invalid("Nib repeated an edit on the same shape or connection.")
		}
		step := NibStep{Kind: kind, Target: target}
		op := &NibOperation{Kind: kind, Target: target}
		if kind == "move_node" {
			near := strings.TrimSpace(raw.Near)
			direction := raw.Direction
			if !state.Movable[target] || (near != "" && (!state.IsKnownAlias(near) || near == target)) ||
				(direction != "left" && direction != "right" && direction != "up" && direction != "down") {
				return invalid("Nib proposed an unsupported node move.")
			}
			step.Near, step.Direction = near, direction
			op.Near, op.Direction = near, direction
		} else {
			from, to := strings.TrimSpace(raw.From), strings.TrimSpace(raw.To)
			if !state.ExistingEdges[target] {
				return invalid("Nib referenced a connection that does not exist or cannot be rewired.")
			}
			if (from != "" && !state.IsKnownAlias(from)) || (to != "" && !state.IsKnownAlias(to)) {
				return invalid("Nib proposed a connection change pointing to an unknown step.")
			}
			if from != "" && from == to {
				return invalid("Nib tried to connect a step to itself.")
			}
			step.From, step.To = from, to
			op.From, op.To = from, to
		}
		state.Mutated[target] = true
		state.OpCount++
		return step, op, nil

	case "note":
		if state.OpCount >= MaxNibOps {
			return invalid("Nib returned too many proposed changes.")
		}
		title := strings.TrimSpace(raw.Title)
		if title == "" {
			title = "Nib note"
		}
		if utf8.RuneCountInString(title) > MaxNibNoteTitleRunes || strings.ContainsAny(title, "<>\r\n\t") || hasUnsafeText(title) {
			return invalid("Nib proposed an invalid note title.")
		}
		md, err := ValidateMarkdown(raw.Markdown)
		if err != nil || md == "" || utf8.RuneCountInString(md) > MaxNibNoteBodyRunes {
			return invalid("Nib proposed an invalid or unsafe note.")
		}
		state.OpCount++
		step := NibStep{Kind: "note", Title: title, Markdown: md}
		op := &NibOperation{Kind: "note", Title: title, Markdown: md}
		return step, op, nil

	default:
		return invalid("Nib returned an unsupported step kind.")
	}
}

func SanitizeNibBannerText(value string, maxRunes int) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > maxRunes || strings.ContainsAny(trimmed, "<>\r\n\t") || hasUnsafeText(trimmed) {
		return ""
	}
	return trimmed
}

func normalizeNibTone(raw string) string {
	switch strings.TrimSpace(raw) {
	case "success", "error", "neutral":
		return strings.TrimSpace(raw)
	default:
		return ""
	}
}

func normalizeNibLane(raw string) string {
	switch strings.TrimSpace(raw) {
	case "above", "main", "below":
		return strings.TrimSpace(raw)
	default:
		return ""
	}
}

func normalizeNibRole(raw string) string {
	switch strings.TrimSpace(raw) {
	case "primary", "error", "retry":
		return strings.TrimSpace(raw)
	default:
		return ""
	}
}

func normalizeNibComponentID(raw string) string {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if len(slug) < 2 || len(slug) > 64 || slug == "bundle" || !nibComponentIDPattern.MatchString(slug) {
		return ""
	}
	return slug
}

func normalizeNibHexColor(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", true
	}
	if !nibHexColorPattern.MatchString(trimmed) {
		return "", false
	}
	return strings.ToLower(trimmed), true
}

func hasUnsafeText(value string) bool {
	return htmlTagPattern.MatchString(value) ||
		eventAttrPattern.MatchString(value) ||
		unsafeSchemePattern.MatchString(value)
}
