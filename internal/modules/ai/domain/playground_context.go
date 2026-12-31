package domain

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

const maxPlaygroundEditBytes = 48 << 10

// PlaygroundEditContext describes an existing local scenario at a specific revision.
type PlaygroundEditContext struct {
	Revision       *int                     `json:"revision"`
	Title          string                   `json:"title"`
	Seed           int                      `json:"seed"`
	Windows        PlaygroundEditWindows    `json:"windows"`
	SelectedNodeID string                   `json:"selectedNodeId,omitempty"`
	Metrics        PlaygroundEditMetrics    `json:"metrics"`
	Nodes          []PlaygroundComponentDef `json:"nodes"`
	Edges          []PlaygroundEdgeDef      `json:"edges"`
}

type PlaygroundEditWindows struct {
	WarmupMs      int `json:"warmupMs"`
	MeasurementMs int `json:"measurementMs"`
	DrainMs       int `json:"drainMs"`
}

type PlaygroundEditMetrics struct {
	NowMs        float64  `json:"nowMs"`
	Status       string   `json:"status"`
	Offered      int      `json:"offered"`
	Succeeded    int      `json:"succeeded"`
	Unsuccessful int      `json:"unsuccessful"`
	P95Ms        *float64 `json:"p95Ms"`
}

func validatePlaygroundEdit(req GenerateRequest) error {
	edit := req.PlaygroundEdit
	if req.NibIntent != NibIntentPlayground || req.NibScope != NibScopeCanvas ||
		len(req.Nodes) != 0 || len(req.Edges) != 0 || len(req.SelectedNodeIDs) != 0 {
		return ErrInvalidRequest("playgroundEdit requires canvas-scoped Playground intent and its own graph context.")
	}
	if edit.Revision == nil || *edit.Revision < 0 {
		return ErrInvalidRequest("playgroundEdit.revision must be a non-negative integer.")
	}
	encoded, err := json.Marshal(edit)
	if err != nil || len(encoded) > maxPlaygroundEditBytes || len(edit.Nodes) > MaxPlaygroundNodes || len(edit.Edges) > MaxPlaygroundEdges {
		return ErrInvalidRequest("playgroundEdit exceeds the maximum snapshot size.")
	}
	if utf8.RuneCountInString(edit.Title) > MaxNodeLabelRunes ||
		edit.Windows.WarmupMs < 0 || edit.Windows.MeasurementMs < 0 || edit.Windows.DrainMs < 0 ||
		edit.Metrics.NowMs < 0 || len(edit.Metrics.Status) > 32 || edit.Metrics.Offered < 0 ||
		edit.Metrics.Succeeded < 0 || edit.Metrics.Unsuccessful < 0 ||
		(edit.Metrics.P95Ms != nil && *edit.Metrics.P95Ms < 0) {
		return ErrInvalidRequest("playgroundEdit contains invalid scenario metadata.")
	}

	nodes := make(map[string]bool, len(edit.Nodes))
	for _, node := range edit.Nodes {
		if !validPlaygroundContextID(node.ID) || nodes[node.ID] || utf8.RuneCountInString(node.Label) > MaxNodeLabelRunes {
			return ErrInvalidRequest("Each playgroundEdit node must have a unique, bounded id and label.")
		}
		if _, known := allowedPlaygroundProfiles[node.ProfileRef]; !known {
			return ErrInvalidRequest("playgroundEdit contains an unsupported profile.")
		}
		for key, value := range node.Params {
			if strings.TrimSpace(key) == "" || len(key) > MaxNodeIDLength {
				return ErrInvalidRequest("playgroundEdit contains an invalid parameter name.")
			}
			switch value.(type) {
			case bool, float64, string:
			default:
				return ErrInvalidRequest("playgroundEdit parameters must be scalar values.")
			}
		}
		nodes[node.ID] = true
	}
	if edit.SelectedNodeID != "" && !nodes[edit.SelectedNodeID] {
		return ErrInvalidRequest("playgroundEdit.selectedNodeId must identify a snapshot node.")
	}
	edges := make(map[string]bool, len(edit.Edges))
	for _, edge := range edit.Edges {
		if !validPlaygroundContextID(edge.ID) || edges[edge.ID] ||
			!nodes[edge.From.NodeID] || !nodes[edge.To.NodeID] ||
			!validPlaygroundContextID(edge.From.Port) || !validPlaygroundContextID(edge.To.Port) ||
			utf8.RuneCountInString(edge.Label) > MaxEdgeLabelRunes {
			return ErrInvalidRequest("Each playgroundEdit edge must have a unique id and valid node endpoints.")
		}
		edges[edge.ID] = true
	}
	return nil
}

func validPlaygroundContextID(id string) bool {
	return id != "" && len(id) <= MaxNibAliasLength && strings.TrimSpace(id) == id
}
