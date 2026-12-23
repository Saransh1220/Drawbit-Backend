package domain

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

const (
	ModeNib Mode = "nib"

	NibProtocolVersion = 1

	NibScopeSelection = "selection"
	NibScopeCanvas    = "canvas"
	NibIntentExplain  = "explain"
	NibIntentEdit     = "edit"

	MaxNibSteps              = 40
	MaxNibOps                = 20
	MaxNibHistoryTurns       = 6
	MaxNibHistoryRunes       = 4000
	MaxNibNotes              = 3
	MaxNibNotesRunes         = 4000
	MaxNibNoteTitleRunes     = 120
	MaxNibSections           = 24
	MaxNibSectionRunes       = 80
	MaxNibReasonRunes        = 120
	MaxNibExplainRunes       = 1200
	MaxNibCoverageRunes      = 240
	MaxNibAliasLength        = 64
	MaxNibNodeLabelRunes     = 64
	MaxNibEdgeLabelRunes     = 40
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

type NibHistoryTurn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type NibStep struct {
	Kind      string   `json:"kind"`
	Target    string   `json:"target,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	Text      string   `json:"text,omitempty"`
	Refs      []string `json:"refs,omitempty"`
	ID        string   `json:"id,omitempty"`
	Label     string   `json:"label,omitempty"`
	NodeKind  string   `json:"nodeKind,omitempty"`
	From      string   `json:"from,omitempty"`
	To        string   `json:"to,omitempty"`
	Near      string   `json:"near,omitempty"`
	Direction string   `json:"direction,omitempty"`
	Title     string   `json:"title,omitempty"`
	Markdown  string   `json:"markdown,omitempty"`
}

type NibOperation struct {
	Kind      string `json:"kind"`
	ID        string `json:"id,omitempty"`
	Target    string `json:"target,omitempty"`
	Label     string `json:"label,omitempty"`
	NodeKind  string `json:"nodeKind,omitempty"`
	From      string `json:"from"`
	To        string `json:"to"`
	Near      string `json:"near"`
	Direction string `json:"direction,omitempty"`
	Title     string `json:"title,omitempty"`
	Markdown  string `json:"markdown,omitempty"`
}

type NibSuggestedNote struct {
	Title    string `json:"title"`
	Markdown string `json:"markdown"`
}

type NibResult struct {
	Version       int               `json:"version"`
	Steps         []NibStep         `json:"steps"`
	Answer        string            `json:"answer"`
	Coverage      string            `json:"coverage,omitempty"`
	Ops           []NibOperation    `json:"ops"`
	SuggestedNote *NibSuggestedNote `json:"suggestedNote,omitempty"`
}

type NibFocusWire struct {
	Target   string `json:"target"`
	Reason   string `json:"reason,omitempty"`
	Markdown string `json:"markdown,omitempty"`
}

type NibNodeWire struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	NodeKind string `json:"nodeKind,omitempty"`
}

type NibEdgeWire struct {
	ID    string `json:"id"`
	From  string `json:"from"`
	To    string `json:"to"`
	Label string `json:"label,omitempty"`
}

type NibEditWire struct {
	Target string `json:"target"`
	Label  string `json:"label"`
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

type NibNoteWire struct {
	Title    string `json:"title,omitempty"`
	Markdown string `json:"markdown"`
}

type NibWirePayload struct {
	Steps    []NibStep       `json:"steps,omitempty"`
	Focus    []NibFocusWire  `json:"focus,omitempty"`
	Nodes    []NibNodeWire   `json:"nodes,omitempty"`
	Edges    []NibEdgeWire   `json:"edges,omitempty"`
	Edits    []NibEditWire   `json:"edits,omitempty"`
	Moves    []NibMoveWire   `json:"moves,omitempty"`
	Rewires  []NibRewireWire `json:"rewires,omitempty"`
	Answer   string          `json:"answer,omitempty"`
	Note     *NibNoteWire    `json:"note,omitempty"`
	Coverage string          `json:"coverage,omitempty"`
}

func HasNibOnlyFields(req GenerateRequest) bool {
	return req.NibVersion != 0 ||
		req.NibScope != "" ||
		req.NibIntent != "" ||
		req.NibContext != nil ||
		len(req.NibHistory) > 0 ||
		len(req.NibNotes) > 0 ||
		req.CanvasID != ""
}

func validateNibRequest(req GenerateRequest) (GenerateRequest, error) {
	if req.NibVersion != NibProtocolVersion {
		return GenerateRequest{}, ErrInvalidRequest("nibVersion must be 1 for Nib mode.")
	}
	if req.NibScope != NibScopeSelection && req.NibScope != NibScopeCanvas {
		return GenerateRequest{}, ErrInvalidRequest("nibScope must be selection or canvas.")
	}
	if req.NibIntent != "" && req.NibIntent != NibIntentExplain && req.NibIntent != NibIntentEdit {
		return GenerateRequest{}, ErrInvalidRequest("Nib intent must be explain or edit.")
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

	req.Nodes = cleanNodes
	req.Edges = cleanEdges
	req.SelectedNodeIDs = cleanSelected
	req.NibNotes = cleanNotes
	req.NibHistory = cleanHistory
	return req, nil
}

// NibAliasState tracks known existing and proposed aliases while validating steps in order.
type NibAliasState struct {
	Existing      map[string]bool
	Proposed      map[string]bool
	EdgeIDs       map[string]bool
	ExistingEdges map[string]bool
	Movable       map[string]bool
	Mutated       map[string]bool
	OpCount       int
}

func NewNibAliasState(req GenerateRequest) *NibAliasState {
	existing := make(map[string]bool, len(req.Nodes))
	movable := make(map[string]bool, len(req.Nodes))
	for _, n := range req.Nodes {
		existing[n.ID] = true
		movable[n.ID] = n.Type != "frame" && !n.Locked
	}
	existingEdges := make(map[string]bool, len(req.Edges))
	for _, e := range req.Edges {
		if e.ID != "" {
			existingEdges[e.ID] = true
		}
	}
	return &NibAliasState{
		Existing:      existing,
		Proposed:      make(map[string]bool),
		EdgeIDs:       make(map[string]bool),
		ExistingEdges: existingEdges,
		Movable:       movable,
		Mutated:       make(map[string]bool),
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
		state.Proposed[id] = true
		state.OpCount++
		step := NibStep{Kind: "node", ID: id, Label: label, NodeKind: nodeKind}
		op := &NibOperation{Kind: "node", ID: id, Label: label, NodeKind: nodeKind}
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
		state.EdgeIDs[id] = true
		state.OpCount++
		step := NibStep{Kind: "edge", ID: id, From: from, To: to, Label: label}
		op := &NibOperation{Kind: "edge", ID: id, From: from, To: to, Label: label}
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

	case "move_node", "rewire_edge":
		target := strings.TrimSpace(raw.Target)
		if state.OpCount >= MaxNibOps || state.Mutated[target] {
			return invalid("Nib proposed too many changes or repeated a geometry edit.")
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
			if !state.ExistingEdges[target] || (from != "" && (!state.IsKnownAlias(from) || from == to)) ||
				(to != "" && !state.IsKnownAlias(to)) {
				return invalid("Nib proposed an unsupported connection change.")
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

func CompleteNibResult(req GenerateRequest, rawContent string) (*NibResult, error) {
	invalid := ErrProviderInvalidOutput("Nib did not return a valid structured response.")
	trimmed := strings.TrimSpace(rawContent)
	if !json.Valid([]byte(trimmed)) {
		return nil, invalid
	}
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	var wire NibWirePayload
	if err := decoder.Decode(&wire); err != nil {
		return nil, invalid
	}

	// Build normalized steps regardless of whether the provider returned the
	// typed top-level object (focus/nodes/edges/edits/answer/note) or legacy steps[].
	rawSteps := wire.Steps
	if len(rawSteps) == 0 {
		for _, n := range wire.Nodes {
			rawSteps = append(rawSteps, NibStep{Kind: "node", ID: n.ID, Label: n.Label, NodeKind: n.NodeKind})
		}
		for _, e := range wire.Edges {
			rawSteps = append(rawSteps, NibStep{Kind: "edge", ID: e.ID, From: e.From, To: e.To, Label: e.Label})
		}
		for _, ed := range wire.Edits {
			rawSteps = append(rawSteps, NibStep{Kind: "edit_label", Target: ed.Target, Label: ed.Label})
		}
		for _, move := range wire.Moves {
			rawSteps = append(rawSteps, NibStep{Kind: "move_node", Target: move.Target, Near: move.Near, Direction: move.Direction})
		}
		for _, edge := range wire.Rewires {
			rawSteps = append(rawSteps, NibStep{Kind: "rewire_edge", Target: edge.Target, From: edge.From, To: edge.To})
		}
		for _, f := range wire.Focus {
			rawSteps = append(rawSteps, NibStep{Kind: "focus", Target: f.Target, Reason: f.Reason, Markdown: f.Markdown})
		}
		if strings.TrimSpace(wire.Answer) != "" {
			rawSteps = append(rawSteps, NibStep{Kind: "explain", Text: wire.Answer})
		}
		if wire.Note != nil && strings.TrimSpace(wire.Note.Markdown) != "" {
			rawSteps = append(rawSteps, NibStep{Kind: "note", Title: wire.Note.Title, Markdown: wire.Note.Markdown})
		}
	}

	if len(rawSteps) == 0 || len(rawSteps) > MaxNibSteps {
		return nil, ErrProviderInvalidOutput("Nib returned an empty or oversized response.")
	}

	state := NewNibAliasState(req)
	steps := make([]NibStep, 0, len(rawSteps))
	ops := make([]NibOperation, 0)
	var answerParts []string
	var suggestedNote *NibSuggestedNote

	for _, rawStep := range rawSteps {
		if req.NibIntent == NibIntentExplain && rawStep.Kind != "focus" && rawStep.Kind != "explain" && rawStep.Kind != "note" {
			continue
		}
		cleanStep, op, err := ValidateNibStep(rawStep, state)
		if err != nil {
			return nil, err
		}
		if cleanStep.Kind == "" {
			continue
		}
		steps = append(steps, cleanStep)
		if cleanStep.Kind == "explain" {
			answerParts = append(answerParts, cleanStep.Text)
		}
		if op != nil {
			ops = append(ops, *op)
			if op.Kind == "note" {
				suggestedNote = &NibSuggestedNote{Title: op.Title, Markdown: op.Markdown}
			}
		}
	}

	coverage := strings.TrimSpace(wire.Coverage)
	if utf8.RuneCountInString(coverage) > MaxNibCoverageRunes || hasUnsafeText(coverage) {
		coverage = ""
	}

	answer := strings.Join(answerParts, "\n\n")
	if answer == "" && len(ops) == 0 {
		return nil, ErrProviderInvalidOutput("Nib did not return an explanation or sketch proposal.")
	}

	return &NibResult{
		Version:       NibProtocolVersion,
		Steps:         steps,
		Answer:        answer,
		Coverage:      coverage,
		Ops:           ops,
		SuggestedNote: suggestedNote,
	}, nil
}

func hasUnsafeText(value string) bool {
	return htmlTagPattern.MatchString(value) ||
		eventAttrPattern.MatchString(value) ||
		unsafeSchemePattern.MatchString(value)
}
