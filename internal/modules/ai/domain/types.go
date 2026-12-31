package domain

import (
	"crypto/sha256"
	"encoding/json"
	"time"
)

type Mode string

const (
	ModeDiagram   Mode = "diagram"
	ModeSketch    Mode = "sketch"
	ModeNodeDocs  Mode = "node_docs"
	ModeInterview Mode = "interview"
)

type Theme string

const (
	ThemeLight Theme = "light"
	ThemeDark  Theme = "dark"
)

const (
	MaxRequestBodyBytes  = 64 << 10  // 64 KiB
	MaxProviderBodyBytes = 128 << 10 // 128 KiB
	MaxPromptRunes       = 4000
	MaxPromptBytes       = 16000
	MaxSelectedNodes     = 25
	MaxContextNodes      = 75
	MaxContextEdges      = 150
	MaxContextCount      = 10000
	MaxNotesCount        = 2000
	MaxNodeIDLength      = 128
	MaxNodeLabelRunes    = 200
	MaxNodeTypeLength    = 48
	MaxEdgeLabelRunes    = 120
	MaxSketchElements    = 120
	MaxSketchPoints      = 200
	MaxSketchTextRunes   = 240
	MaxSketchFontRunes   = 80
	MaxSketchCoord       = 5000.0
	MaxMermaidBytes      = 24000
	MaxMermaidLines      = 200
	MaxMermaidNodes      = 80
	MaxMermaidEdges      = 150
	MaxMarkdownBytes     = 16000
	MaxAnswerBytes       = 4000
	MaxNodeDocsCount     = 25
	MaxRetryAfterSeconds = 3600
	PendingLeaseTTL      = 60 * time.Second
	ReplayPayloadTTL     = 5 * time.Minute
	ReceiptRetentionTTL  = 24 * time.Hour
	ReplayAADPrefix      = "drawbit:ai:replay:v1:"
)

type ContextSummary struct {
	ElementCount int `json:"elementCount,omitempty"`
	NotesCount   int `json:"notesCount,omitempty"`
}

type NodeInput struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Type   string `json:"type"`
	Locked bool   `json:"locked,omitempty"`
}

type EdgeInput struct {
	ID     string `json:"id,omitempty"`
	FromID string `json:"fromId"`
	ToID   string `json:"toId"`
	Label  string `json:"label,omitempty"`
}

type GenerateRequest struct {
	SelectionEdit     bool                   `json:"selectionEdit,omitempty"`
	DetailedNote      bool                   `json:"detailedNote,omitempty"`
	NibVersion        int                    `json:"nibVersion,omitempty"`
	NibScope          string                 `json:"nibScope,omitempty"`
	NibIntent         string                 `json:"nibIntent,omitempty"`
	PlaygroundEdit    *PlaygroundEditContext `json:"playgroundEdit,omitempty"`
	CanvasID          string                 `json:"canvasId,omitempty"`
	NibContext        *NibContextMeta        `json:"nibContext,omitempty"`
	NibNotes          []NibNoteInput         `json:"nibNotes,omitempty"`
	NibAvailableNotes []NibNoteMeta          `json:"nibAvailableNotes,omitempty"`
	NibHistory        []NibHistoryTurn       `json:"nibHistory,omitempty"`
	RequestID         string                 `json:"requestId"`
	Mode              Mode                   `json:"mode"`
	Prompt            string                 `json:"prompt,omitempty"`
	Theme             Theme                  `json:"theme,omitempty"`
	Context           *ContextSummary        `json:"context,omitempty"`
	SelectedNodeIDs   []string               `json:"selectedNodeIds,omitempty"`
	Nodes             []NodeInput            `json:"nodes,omitempty"`
	Edges             []EdgeInput            `json:"edges,omitempty"`
}

// Fingerprint computes a canonical SHA-256 digest of the validated request input
// so duplicate request IDs can distinguish safe retries from conflicting bodies.
func (r GenerateRequest) Fingerprint() [32]byte {
	type canonical struct {
		Mode              Mode                   `json:"mode"`
		Prompt            string                 `json:"prompt"`
		Theme             Theme                  `json:"theme"`
		Context           *ContextSummary        `json:"context,omitempty"`
		SelectedNodeIDs   []string               `json:"selectedNodeIds,omitempty"`
		Nodes             []NodeInput            `json:"nodes,omitempty"`
		Edges             []EdgeInput            `json:"edges,omitempty"`
		NibVersion        int                    `json:"nibVersion,omitempty"`
		NibScope          string                 `json:"nibScope,omitempty"`
		NibIntent         string                 `json:"nibIntent,omitempty"`
		PlaygroundEdit    *PlaygroundEditContext `json:"playgroundEdit,omitempty"`
		CanvasID          string                 `json:"canvasId,omitempty"`
		NibContext        *NibContextMeta        `json:"nibContext,omitempty"`
		NibNotes          []NibNoteInput         `json:"nibNotes,omitempty"`
		NibAvailableNotes []NibNoteMeta          `json:"nibAvailableNotes,omitempty"`
		NibHistory        []NibHistoryTurn       `json:"nibHistory,omitempty"`
	}
	payload, _ := json.Marshal(canonical{
		Mode:              r.Mode,
		Prompt:            r.Prompt,
		Theme:             r.Theme,
		Context:           r.Context,
		SelectedNodeIDs:   r.SelectedNodeIDs,
		Nodes:             r.Nodes,
		Edges:             r.Edges,
		NibVersion:        r.NibVersion,
		NibScope:          r.NibScope,
		NibIntent:         r.NibIntent,
		PlaygroundEdit:    r.PlaygroundEdit,
		CanvasID:          r.CanvasID,
		NibContext:        r.NibContext,
		NibNotes:          r.NibNotes,
		NibAvailableNotes: r.NibAvailableNotes,
		NibHistory:        r.NibHistory,
	})
	return sha256.Sum256(payload)
}

type SketchPoint struct {
	X float64  `json:"x"`
	Y float64  `json:"y"`
	T *float64 `json:"t,omitempty"`
}

type SketchElement struct {
	Type            string        `json:"type"`
	X1              float64       `json:"x1"`
	Y1              float64       `json:"y1"`
	X2              float64       `json:"x2"`
	Y2              float64       `json:"y2"`
	Points          []SketchPoint `json:"points,omitempty"`
	Curve           *SketchPoint  `json:"curve,omitempty"`
	Text            string        `json:"text,omitempty"`
	FontSize        *float64      `json:"fontSize,omitempty"`
	FontFamily      string        `json:"fontFamily,omitempty"`
	StrokeColor     string        `json:"strokeColor,omitempty"`
	StrokeWidth     *float64      `json:"strokeWidth,omitempty"`
	StrokeStyle     string        `json:"strokeStyle,omitempty"`
	StrokeOpacity   *float64      `json:"strokeOpacity,omitempty"`
	CornerRadius    *float64      `json:"cornerRadius,omitempty"`
	BackgroundColor string        `json:"backgroundColor,omitempty"`
	FillStyle       string        `json:"fillStyle,omitempty"`
	FillSketchiness *float64      `json:"fillSketchiness,omitempty"`
	FillOpacity     *float64      `json:"fillOpacity,omitempty"`
	Roughness       *float64      `json:"roughness,omitempty"`
	ArrowLabel      string        `json:"arrowLabel,omitempty"`
}

type SketchPayload struct {
	Elements []SketchElement `json:"elements"`
}

type NodeDoc struct {
	NodeID   string `json:"nodeId"`
	Markdown string `json:"markdown"`
}

type CreditState struct {
	Remaining int
	Limit     int
	ResetAt   time.Time
}

type LabelEdit struct {
	NodeID string `json:"nodeId"`
	Label  string `json:"label"`
}

type FlowNode struct {
	Label string `json:"label"`
	Kind  string `json:"kind"`
}

type FlowEdge struct {
	From  int    `json:"from"`
	To    int    `json:"to"`
	Label string `json:"label"`
}

type FlowDiagram struct {
	Nodes []FlowNode `json:"nodes"`
	Edges []FlowEdge `json:"edges"`
}

type GenerateResponse struct {
	Flow             *FlowDiagram   `json:"flow,omitempty"`
	Edits            []LabelEdit    `json:"edits,omitempty"`
	Nib              *NibResult     `json:"nib,omitempty"`
	MetadataOnly     bool           `json:"-"`
	RequestID        string         `json:"requestId"`
	Answer           string         `json:"answer,omitempty"`
	Mermaid          string         `json:"mermaid,omitempty"`
	Markdown         string         `json:"markdown,omitempty"`
	Sketch           *SketchPayload `json:"sketch,omitempty"`
	NodeDocs         []NodeDoc      `json:"nodeDocs,omitempty"`
	CreditsRemaining int            `json:"creditsRemaining"`
	CreditsLimit     int            `json:"creditsLimit"`
	CreditsResetAt   *time.Time     `json:"creditsResetAt,omitempty"`
}

// ToolDef describes a typed function tool exposed to the model.
type ToolDef struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// ToolCall represents a completed, assembled tool invocation returned by the provider.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// ProviderStreamEvent carries incremental text or tool-lifecycle updates from SSE streaming.
type ProviderStreamEvent struct {
	Kind      string // "text" | "tool_start"
	Text      string
	ToolIndex int
	ToolName  string
}

// ProviderMessage represents a role-scoped chat message for multi-round tool conversations.
type ProviderMessage struct {
	Role       string     `json:"role"` // "system" | "user" | "assistant" | "tool"
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"toolCalls,omitempty"`
	ToolCallID string     `json:"toolCallId,omitempty"`
}

// ProviderRequest is passed to a Generator adapter (OpenRouter/Groq or fake in tests).
type ProviderRequest struct {
	Provider       string
	Model          string
	PlainText      bool
	Mode           Mode
	SystemPrompt   string
	UserPrompt     string
	Messages       []ProviderMessage
	MaxTokens      int
	SchemaName     string
	JSONSchema     map[string]any
	Tools          []ToolDef
	ToolChoice     string
	ForcedToolName string
}

type ProviderResponse struct {
	Content      string
	ToolCalls    []ToolCall
	FinishReason string
	StatusCode   int
}
