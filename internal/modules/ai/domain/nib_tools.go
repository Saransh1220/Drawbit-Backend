package domain

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

const (
	ToolCreateDiagram        = "create_diagram"
	ToolCreateMermaidDiagram = "create_mermaid_diagram"
	ToolExplainNodes         = "explain_nodes"
	ToolAddSteps             = "add_steps"
	ToolRecolorShapes        = "recolor_shapes"
	ToolRenameShapes         = "rename_shapes"
	ToolMoveShapes           = "move_shapes"
	ToolCreateNote           = "create_note"
	ToolAskClarification     = "ask_clarification"
)

type CreateDiagramArgs struct {
	Title    string        `json:"title"`
	Subtitle string        `json:"subtitle"`
	Answer   string        `json:"answer"`
	Nodes    []NibNodeWire `json:"nodes"`
	Edges    []NibEdgeWire `json:"edges"`
}

type CreateMermaidArgs struct {
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Answer   string `json:"answer"`
	Mermaid  string `json:"mermaid"`
}

type ExplainNodesArgs struct {
	Answer string         `json:"answer"`
	Focus  []NibFocusWire `json:"focus"`
}

type AddStepsArgs struct {
	Answer  string          `json:"answer"`
	Nodes   []NibNodeWire   `json:"nodes"`
	Edges   []NibEdgeWire   `json:"edges"`
	Rewires []NibRewireWire `json:"rewires"`
}

type RecolorShapesArgs struct {
	Answer string         `json:"answer"`
	Styles []NibStyleWire `json:"styles"`
}

type RenameShapesArgs struct {
	Answer string        `json:"answer"`
	Edits  []NibEditWire `json:"edits"`
}

type MoveShapesArgs struct {
	Answer string        `json:"answer"`
	Moves  []NibMoveWire `json:"moves"`
}

type CreateNoteArgs struct {
	Title    string `json:"title"`
	Markdown string `json:"markdown"`
}

type AskClarificationArgs struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
}

func decodeStrictArgs(raw string, dst any) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return ErrProviderInvalidOutput("Nib returned malformed tool arguments.")
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return ErrProviderInvalidOutput("Nib returned invalid tool arguments.")
	}
	return nil
}

// NibToolTurn holds accumulated validated state while applying one or more tool calls in a single turn.
type NibToolTurn struct {
	Req               GenerateRequest
	State             *NibAliasState
	Title             string
	Subtitle          string
	Mermaid           string
	Steps             []NibStep
	Ops               []NibOperation
	Playground        *PlaygroundBlueprint
	PlaygroundGraph   *ProposePlaygroundResult
	PlaygroundMapping *MapPlaygroundSelectionResult
	PlaygroundPatch   *ProposePlaygroundPatchResult
	AnswerParts       []string
	SuggestedNote     *NibSuggestedNote
	Clarification     *NibClarification
	HasDiagram        bool
	HasMutation       bool
}

func NewNibToolTurn(req GenerateRequest) *NibToolTurn {
	return &NibToolTurn{
		Req:   req,
		State: NewNibAliasState(req),
	}
}

func (t *NibToolTurn) appendAnswer(text string) error {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	if utf8.RuneCountInString(trimmed) > MaxNibExplainRunes {
		trimmed = string([]rune(trimmed)[:MaxNibExplainRunes])
	}
	if hasUnsafeText(trimmed) {
		return ErrProviderInvalidOutput("Nib returned unsafe content in an explanation.")
	}
	t.AnswerParts = append(t.AnswerParts, trimmed)
	t.Steps = append(t.Steps, NibStep{Kind: "explain", Text: trimmed})
	return nil
}

func (t *NibToolTurn) applyNodesAndEdges(nodes []NibNodeWire, edges []NibEdgeWire) error {
	for _, n := range nodes {
		raw := NibStep{Kind: "node", ID: n.ID, Label: n.Label, NodeKind: n.NodeKind, Tone: n.Tone, Lane: n.Lane, ComponentID: n.ComponentID}
		step, op, err := ValidateNibStep(raw, t.State)
		if err != nil {
			// Skip echoed copies of existing nodes (same alias and label) on expansion calls.
			id := strings.TrimSpace(n.ID)
			if t.State.Existing[id] && strings.EqualFold(strings.TrimSpace(n.Label), t.State.ExistingLabels[id]) {
				continue
			}
			return err
		}
		if step.Kind != "" {
			t.Steps = append(t.Steps, step)
		}
		if op != nil {
			t.Ops = append(t.Ops, *op)
		}
	}
	for _, e := range edges {
		raw := NibStep{Kind: "edge", ID: e.ID, From: e.From, To: e.To, Label: e.Label, Role: e.Role}
		step, op, err := ValidateNibStep(raw, t.State)
		if err != nil {
			if strings.Contains(err.Error(), "unknown endpoint") {
				continue
			}
			return err
		}
		if step.Kind != "" {
			t.Steps = append(t.Steps, step)
		}
		if op != nil {
			t.Ops = append(t.Ops, *op)
		}
	}
	return nil
}

// ApplyCall validates a single tool call against turn invariants and mutates t atomically on success.
func (t *NibToolTurn) ApplyCall(call ToolCall) error {
	if t.Req.NibIntent == NibIntentPlayground &&
		call.Name != ToolProposeCheckoutPlayground &&
		call.Name != ToolProposePlayground &&
		call.Name != ToolMapPlaygroundSelection &&
		call.Name != ToolProposePlaygroundPatch &&
		call.Name != ToolAskClarification {
		return ErrProviderInvalidOutput("Nib requested an action not allowed in Design Playground mode.")
	}
	switch call.Name {
	case ToolProposePlayground:
		if t.Req.NibIntent != NibIntentPlayground {
			return ErrProviderInvalidOutput("Design Playground proposals require playground intent.")
		}
		if t.Clarification != nil || t.Playground != nil || t.PlaygroundGraph != nil || t.PlaygroundMapping != nil || t.PlaygroundPatch != nil {
			return ErrProviderInvalidOutput("Nib proposed conflicting playground actions in one turn.")
		}
		var args ProposePlaygroundArgs
		if err := decodeStrictArgs(call.Arguments, &args); err != nil {
			return err
		}
		scenario, err := ValidatePlaygroundScenarioGraph(PlaygroundScenarioGraph{
			Version: PlaygroundScenarioVersion,
			ID:      args.ID,
			Title:   args.Title,
			Nodes:   args.Nodes,
			Edges:   args.Edges,
			Faults:  args.Faults,
		})
		if err != nil {
			return err
		}
		t.PlaygroundGraph = &ProposePlaygroundResult{
			Scenario:    scenario,
			Assumptions: validateAssumptions(args.Assumptions),
		}
		t.Title = scenario.Title
		t.HasDiagram = true
		t.HasMutation = true
		return t.appendAnswer(args.Answer)

	case ToolMapPlaygroundSelection:
		if t.Req.NibIntent != NibIntentPlayground {
			return ErrProviderInvalidOutput("Design Playground mapping requires playground intent.")
		}
		if t.Clarification != nil || t.Playground != nil || t.PlaygroundGraph != nil || t.PlaygroundMapping != nil || t.PlaygroundPatch != nil {
			return ErrProviderInvalidOutput("Nib proposed conflicting playground actions in one turn.")
		}
		var args MapPlaygroundSelectionArgs
		if err := decodeStrictArgs(call.Arguments, &args); err != nil {
			return err
		}
		mapped, err := validatePlaygroundMapping(t.Req, args)
		if err != nil {
			return err
		}
		t.PlaygroundMapping = mapped
		t.HasMutation = true
		return t.appendAnswer(args.Answer)

	case ToolProposePlaygroundPatch:
		if t.Req.NibIntent != NibIntentPlayground {
			return ErrProviderInvalidOutput("Design Playground patch requires playground intent.")
		}
		if t.Clarification != nil || t.Playground != nil || t.PlaygroundGraph != nil || t.PlaygroundMapping != nil || t.PlaygroundPatch != nil {
			return ErrProviderInvalidOutput("Nib proposed conflicting playground actions in one turn.")
		}
		var args ProposePlaygroundPatchArgs
		if err := decodeStrictArgs(call.Arguments, &args); err != nil {
			return err
		}
		if edit := t.Req.PlaygroundEdit; edit != nil && (edit.Revision == nil || args.BaseRevision == nil || *args.BaseRevision != *edit.Revision) {
			return ErrProviderInvalidOutput("Nib returned a patch for a different Playground revision.")
		}
		patch, err := validatePlaygroundPatch(args)
		if err != nil {
			return err
		}
		t.PlaygroundPatch = patch
		t.HasMutation = true
		return t.appendAnswer(args.Answer)
	case ToolProposeCheckoutPlayground:
		if t.Req.NibIntent != NibIntentPlayground {
			return ErrProviderInvalidOutput("Design Playground proposals require playground intent.")
		}
		if t.Clarification != nil {
			return ErrProviderInvalidOutput("Nib cannot combine a playground proposal with a clarification question.")
		}
		if t.Playground != nil || t.HasDiagram || t.Mermaid != "" {
			return ErrProviderInvalidOutput("Nib proposed conflicting playground blueprints in one turn.")
		}
		var args ProposeCheckoutPlaygroundArgs
		if err := decodeStrictArgs(call.Arguments, &args); err != nil {
			return err
		}
		bp, err := ValidatePlaygroundBlueprint(PlaygroundBlueprint{
			Version:      PlaygroundBlueprintVersion,
			TemplateKind: PlaygroundTemplateCheckout,
			Title:        args.Title,
			Config: PlaygroundTemplateConfig{
				QueueCapacity:     args.QueueCapacity,
				ProcessingDelayMs: args.ProcessingDelayMs,
				RetryDelayMs:      args.RetryDelayMs,
				MaxAttempts:       args.MaxAttempts,
			},
		})
		if err != nil {
			return err
		}
		t.Playground = &bp
		t.Title = bp.Title
		t.HasDiagram = true
		t.HasMutation = true
		return t.appendAnswer(args.Answer)

	case ToolCreateDiagram:
		if t.Clarification != nil {
			return ErrProviderInvalidOutput("Nib cannot combine a diagram with a clarification question.")
		}
		if t.HasDiagram || t.Mermaid != "" {
			return ErrProviderInvalidOutput("Nib proposed conflicting diagrams in one turn.")
		}
		var args CreateDiagramArgs
		if err := decodeStrictArgs(call.Arguments, &args); err != nil {
			return err
		}
		if len(args.Nodes) == 0 {
			return ErrProviderInvalidOutput("Nib proposed an empty diagram.")
		}
		if err := t.applyNodesAndEdges(args.Nodes, args.Edges); err != nil {
			return err
		}
		t.Title = SanitizeNibBannerText(args.Title, MaxNibTitleRunes)
		t.Subtitle = SanitizeNibBannerText(args.Subtitle, MaxNibSubtitleRunes)
		t.HasDiagram = true
		t.HasMutation = true
		return t.appendAnswer(args.Answer)

	case ToolCreateMermaidDiagram:
		if t.Clarification != nil {
			return ErrProviderInvalidOutput("Nib cannot combine a diagram with a clarification question.")
		}
		if t.HasDiagram || t.Mermaid != "" {
			return ErrProviderInvalidOutput("Nib proposed conflicting diagrams in one turn.")
		}
		var args CreateMermaidArgs
		if err := decodeStrictArgs(call.Arguments, &args); err != nil {
			return err
		}
		validated, err := ValidateMermaid(args.Mermaid)
		if err != nil {
			return err
		}
		t.Title = SanitizeNibBannerText(args.Title, MaxNibTitleRunes)
		t.Subtitle = SanitizeNibBannerText(args.Subtitle, MaxNibSubtitleRunes)
		t.Mermaid = validated
		t.HasDiagram = true
		t.HasMutation = true
		return t.appendAnswer(args.Answer)

	case ToolExplainNodes:
		if t.Clarification != nil {
			return ErrProviderInvalidOutput("Nib cannot combine an explanation with a clarification question.")
		}
		var args ExplainNodesArgs
		if err := decodeStrictArgs(call.Arguments, &args); err != nil {
			return err
		}
		for _, f := range args.Focus {
			step, _, err := ValidateNibStep(NibStep{Kind: "focus", Target: f.Target, Reason: f.Reason, Markdown: f.Markdown}, t.State)
			if err != nil {
				return err
			}
			if step.Kind != "" {
				t.Steps = append(t.Steps, step)
			}
		}
		return t.appendAnswer(args.Answer)

	case ToolAddSteps:
		if t.Clarification != nil {
			return ErrProviderInvalidOutput("Nib cannot combine canvas edits with a clarification question.")
		}
		if len(t.Req.Nodes) == 0 {
			return ErrProviderInvalidOutput("Nib cannot expand an empty canvas.")
		}
		var args AddStepsArgs
		if err := decodeStrictArgs(call.Arguments, &args); err != nil {
			return err
		}
		if err := t.applyNodesAndEdges(args.Nodes, args.Edges); err != nil {
			return err
		}
		for _, rw := range args.Rewires {
			step, op, err := ValidateNibStep(NibStep{Kind: "rewire_edge", Target: rw.Target, From: rw.From, To: rw.To}, t.State)
			if err != nil {
				return err
			}
			if step.Kind != "" {
				t.Steps = append(t.Steps, step)
			}
			if op != nil {
				t.Ops = append(t.Ops, *op)
			}
		}
		if len(args.Nodes) > 0 || len(args.Edges) > 0 || len(args.Rewires) > 0 {
			t.HasMutation = true
		}
		return t.appendAnswer(args.Answer)

	case ToolRecolorShapes:
		if t.Clarification != nil {
			return ErrProviderInvalidOutput("Nib cannot combine color changes with a clarification question.")
		}
		var args RecolorShapesArgs
		if err := decodeStrictArgs(call.Arguments, &args); err != nil {
			return err
		}
		if len(args.Styles) == 0 {
			return ErrProviderInvalidOutput("Nib proposed no color edits.")
		}
		for _, st := range args.Styles {
			step, op, err := ValidateNibStep(NibStep{
				Kind:        "edit_style",
				Target:      st.Target,
				FillColor:   st.FillColor,
				StrokeColor: st.StrokeColor,
				TextColor:   st.TextColor,
			}, t.State)
			if err != nil {
				return err
			}
			t.Steps = append(t.Steps, step)
			if op != nil {
				t.Ops = append(t.Ops, *op)
			}
		}
		t.HasMutation = true
		return t.appendAnswer(args.Answer)

	case ToolRenameShapes:
		if t.Clarification != nil {
			return ErrProviderInvalidOutput("Nib cannot combine label changes with a clarification question.")
		}
		var args RenameShapesArgs
		if err := decodeStrictArgs(call.Arguments, &args); err != nil {
			return err
		}
		if len(args.Edits) == 0 {
			return ErrProviderInvalidOutput("Nib proposed no label edits.")
		}
		for _, ed := range args.Edits {
			step, op, err := ValidateNibStep(NibStep{Kind: "edit_label", Target: ed.Target, Label: ed.Label}, t.State)
			if err != nil {
				return err
			}
			t.Steps = append(t.Steps, step)
			if op != nil {
				t.Ops = append(t.Ops, *op)
			}
		}
		t.HasMutation = true
		return t.appendAnswer(args.Answer)

	case ToolMoveShapes:
		if t.Clarification != nil {
			return ErrProviderInvalidOutput("Nib cannot combine moves with a clarification question.")
		}
		var args MoveShapesArgs
		if err := decodeStrictArgs(call.Arguments, &args); err != nil {
			return err
		}
		for _, mv := range args.Moves {
			step, op, err := ValidateNibStep(NibStep{Kind: "move_node", Target: mv.Target, Near: mv.Near, Direction: mv.Direction}, t.State)
			if err != nil {
				return err
			}
			t.Steps = append(t.Steps, step)
			if op != nil {
				t.Ops = append(t.Ops, *op)
			}
		}
		if len(args.Moves) > 0 {
			t.HasMutation = true
		}
		return t.appendAnswer(args.Answer)

	case ToolCreateNote:
		if t.Clarification != nil {
			return ErrProviderInvalidOutput("Nib cannot combine a note with a clarification question.")
		}
		var args CreateNoteArgs
		if err := decodeStrictArgs(call.Arguments, &args); err != nil {
			return err
		}
		step, op, err := ValidateNibStep(NibStep{Kind: "note", Title: args.Title, Markdown: args.Markdown}, t.State)
		if err != nil {
			return err
		}
		t.Steps = append(t.Steps, step)
		if op != nil {
			t.Ops = append(t.Ops, *op)
			t.SuggestedNote = &NibSuggestedNote{Title: op.Title, Markdown: op.Markdown}
		}
		return nil

	case ToolAskClarification:
		if t.HasMutation || len(t.Steps) > 0 {
			return ErrProviderInvalidOutput("Nib cannot combine a clarification question with other actions.")
		}
		var args AskClarificationArgs
		if err := decodeStrictArgs(call.Arguments, &args); err != nil {
			return err
		}
		q := strings.TrimSpace(args.Question)
		if q == "" || utf8.RuneCountInString(q) > MaxNibClarifyRunes || hasUnsafeText(q) {
			return ErrProviderInvalidOutput("Nib returned an invalid clarifying question.")
		}
		var opts []string
		for _, rawOpt := range args.Options {
			if len(opts) >= MaxNibClarifyOptions {
				break
			}
			opt := strings.TrimSpace(rawOpt)
			if opt == "" || utf8.RuneCountInString(opt) > MaxNibClarifyOptRunes || strings.ContainsAny(opt, "<>\r\n\t") || hasUnsafeText(opt) {
				continue
			}
			opts = append(opts, opt)
		}
		t.Clarification = &NibClarification{Question: q, Options: opts}
		return t.appendAnswer(q)

	default:
		return ErrProviderInvalidOutput("Nib requested an unsupported action.")
	}
}

// CompleteNibToolTurn validates the provider's plain text and tool calls into a canonical NibResult.
func CompleteNibToolTurn(req GenerateRequest, content string, calls []ToolCall) (*NibResult, error) {
	if len(calls) > MaxNibToolCalls {
		return nil, ErrProviderInvalidOutput("Nib requested too many actions in one turn.")
	}
	turn := NewNibToolTurn(req)
	for _, call := range calls {
		if err := turn.ApplyCall(call); err != nil {
			return nil, err
		}
	}
	if text := strings.TrimSpace(content); text != "" && turn.Clarification == nil {
		if err := turn.appendAnswer(text); err != nil {
			return nil, err
		}
	}

	// Deduplicate identical consecutive/repeated answers while keeping natural order.
	seen := make(map[string]bool, len(turn.AnswerParts))
	unique := make([]string, 0, len(turn.AnswerParts))
	for _, part := range turn.AnswerParts {
		if !seen[part] {
			seen[part] = true
			unique = append(unique, part)
		}
	}
	answer := strings.Join(unique, "\n\n")
	if answer == "" && len(turn.Ops) == 0 && turn.Mermaid == "" && turn.Playground == nil && turn.PlaygroundGraph == nil && turn.PlaygroundMapping == nil && turn.PlaygroundPatch == nil && turn.Clarification == nil {
		return nil, ErrProviderInvalidOutput("Nib did not return an answer or action.")
	}

	return &NibResult{
		Version:           NibProtocolVersion,
		Title:             turn.Title,
		Subtitle:          turn.Subtitle,
		Mermaid:           turn.Mermaid,
		Steps:             turn.Steps,
		Answer:            answer,
		Ops:               turn.Ops,
		Playground:        turn.Playground,
		PlaygroundGraph:   turn.PlaygroundGraph,
		PlaygroundMapping: turn.PlaygroundMapping,
		PlaygroundPatch:   turn.PlaygroundPatch,
		SuggestedNote:     turn.SuggestedNote,
		Clarification:     turn.Clarification,
	}, nil
}
