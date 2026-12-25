package application

import (
	"context"
	"strings"
	"testing"

	"github.com/drawbit/backend/internal/modules/ai/domain"
)

type fakeToolStreamer struct {
	events   []domain.ProviderStreamEvent
	response domain.ProviderResponse
	lastReq  domain.ProviderRequest
}

func (f *fakeToolStreamer) Stream(context.Context, domain.ProviderRequest, func(string) error) (domain.ProviderResponse, error) {
	return f.response, nil
}

func (f *fakeToolStreamer) StreamTools(_ context.Context, req domain.ProviderRequest, emit func(domain.ProviderStreamEvent) error) (domain.ProviderResponse, error) {
	f.lastReq = req
	for _, ev := range f.events {
		if err := emit(ev); err != nil {
			return domain.ProviderResponse{}, err
		}
	}
	return f.response, nil
}

func assertStrictSchemaObject(t *testing.T, path string, schema map[string]any) {
	t.Helper()
	if schema["type"] == "array" {
		if items, ok := schema["items"].(map[string]any); ok {
			assertStrictSchemaObject(t, path+"[]", items)
		}
		return
	}
	if schema["type"] != "object" {
		if enums, ok := schema["enum"].([]string); ok && len(enums) == 0 {
			t.Fatalf("%s has empty enum slice", path)
		}
		return
	}
	if schema["additionalProperties"] != false {
		t.Fatalf("%s must set additionalProperties: false for strict mode", path)
	}
	props, _ := schema["properties"].(map[string]any)
	reqSlice, _ := schema["required"].([]string)
	reqSet := make(map[string]bool, len(reqSlice))
	for _, r := range reqSlice {
		reqSet[r] = true
	}
	for name, rawProp := range props {
		if !reqSet[name] {
			t.Fatalf("%s.%s must be listed in required for strict mode", path, name)
		}
		if propMap, ok := rawProp.(map[string]any); ok {
			assertStrictSchemaObject(t, path+"."+name, propMap)
		}
	}
}

func TestNibToolRegistry_StrictSchemasAndContextualFiltering(t *testing.T) {
	cases := []struct {
		name string
		req  domain.GenerateRequest
		want []string
		deny []string
	}{
		{
			name: "blank canvas",
			req:  domain.GenerateRequest{Mode: domain.ModeNib, NibScope: domain.NibScopeCanvas},
			want: []string{domain.ToolCreateDiagram, domain.ToolCreateMermaidDiagram, domain.ToolCreateNote, domain.ToolAskClarification},
			deny: []string{domain.ToolAddSteps, domain.ToolRecolorShapes, domain.ToolRenameShapes, domain.ToolMoveShapes, domain.ToolExplainNodes},
		},
		{
			name: "locked-only canvas",
			req: domain.GenerateRequest{
				Mode:  domain.ModeNib,
				Nodes: []domain.NodeInput{{ID: "n1", Label: "Locked", Type: "rectangle", Locked: true}},
			},
			want: []string{domain.ToolExplainNodes, domain.ToolAddSteps},
			deny: []string{domain.ToolRecolorShapes, domain.ToolRenameShapes, domain.ToolMoveShapes},
		},
		{
			name: "editable graph with edges",
			req: domain.GenerateRequest{
				Mode:  domain.ModeNib,
				Nodes: []domain.NodeInput{{ID: "n1", Label: "Start", Type: "rectangle"}},
				Edges: []domain.EdgeInput{{ID: "a1", FromID: "n1", ToID: "n1"}},
			},
			want: []string{domain.ToolExplainNodes, domain.ToolAddSteps, domain.ToolRecolorShapes, domain.ToolRenameShapes, domain.ToolMoveShapes, domain.ToolCreateNote, domain.ToolAskClarification},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tools := enabledNibTools(tc.req)
			seen := make(map[string]bool, len(tools))
			for _, tool := range tools {
				seen[tool.Name] = true
				assertStrictSchemaObject(t, tool.Name, tool.Parameters)
			}
			for _, name := range tc.want {
				if !seen[name] {
					t.Fatalf("expected tool %q to be enabled", name)
				}
			}
			for _, name := range tc.deny {
				if seen[name] {
					t.Fatalf("expected tool %q to be filtered out", name)
				}
			}
		})
	}
}

func TestStreamNib_DispatchesStatusesAndNoteMetadata(t *testing.T) {
	req := domain.GenerateRequest{
		RequestID:         "11111111-1111-4111-8111-111111111111",
		Mode:              domain.ModeNib,
		Theme:             domain.ThemeDark,
		Prompt:            "Change color to blue",
		NibVersion:        1,
		NibScope:          domain.NibScopeSelection,
		SelectedNodeIDs:   []string{"n1"},
		Nodes:             []domain.NodeInput{{ID: "n1", Label: "API", Type: "rectangle"}},
		NibAvailableNotes: []domain.NibNoteMeta{{ID: "note-1", Title: "Architecture Doc"}},
	}

	streamer := &fakeToolStreamer{
		events: []domain.ProviderStreamEvent{
			{Kind: "tool_start", ToolIndex: 0, ToolName: domain.ToolRecolorShapes},
		},
		response: domain.ProviderResponse{
			FinishReason: "tool_calls",
			ToolCalls: []domain.ToolCall{
				{ID: "call_1", Name: domain.ToolRecolorShapes, Arguments: `{"answer":"Drafted blue color.","styles":[{"target":"n1","fillColor":"#1e3a5f","strokeColor":"#60a5fa","textColor":"#f8fafc"}]}`},
			},
		},
	}

	var statuses []string
	_, err := streamNib(context.Background(), streamer, domain.ProviderRequest{Mode: domain.ModeNib}, req, nil, func(u StreamUpdate) error {
		if u.Event == "status" {
			statuses = append(statuses, u.Status)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("streamNib failed: %v", err)
	}
	if strings.Join(statuses, ",") != "thinking,sketching" {
		t.Fatalf("statuses = %v, want [thinking sketching]", statuses)
	}
	if streamer.lastReq.ToolChoice != "auto" || len(streamer.lastReq.Tools) == 0 {
		t.Fatalf("expected tools and auto tool_choice, got %+v", streamer.lastReq)
	}
	if !strings.Contains(streamer.lastReq.UserPrompt, "Architecture Doc") || !strings.Contains(streamer.lastReq.SystemPrompt, "dark") {
		t.Fatalf("expected note metadata and theme in request prompts")
	}
}
