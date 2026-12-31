package application

import (
	"context"
	"slices"

	"github.com/drawbit/backend/internal/modules/ai/domain"
)

func streamNib(ctx context.Context, generator toolStreamingGenerator, req domain.ProviderRequest, input domain.GenerateRequest, catalog *CatalogIndex, emit func(StreamUpdate) error) (domain.ProviderResponse, error) {
	req.SystemPrompt = buildNibSystemPrompt(input, catalog)
	req.UserPrompt = buildNibUserPayload(input)
	req.SchemaName = ""
	req.JSONSchema = nil
	req.PlainText = false
	req.Tools = enabledNibTools(input)
	req.ToolChoice = "auto"
	allowedTool := func(name string) bool {
		return slices.ContainsFunc(req.Tools, func(tool domain.ToolDef) bool { return tool.Name == name })
	}

	if err := emit(StreamUpdate{Event: "status", Status: "thinking"}); err != nil {
		return domain.ProviderResponse{}, err
	}

	lastStatus := "thinking"
	response, err := generator.StreamTools(ctx, req, func(ev domain.ProviderStreamEvent) error {
		switch ev.Kind {
		case "tool_start":
			if !allowedTool(ev.ToolName) {
				return nil
			}
			nextStatus := nibToolStatus(ev.ToolName)
			if nextStatus != lastStatus {
				lastStatus = nextStatus
				return emit(StreamUpdate{Event: "status", Status: nextStatus})
			}
		case "text":
			if lastStatus == "thinking" {
				lastStatus = "explaining"
				return emit(StreamUpdate{Event: "status", Status: "explaining"})
			}
		}
		return nil
	})
	if err != nil {
		return response, err
	}
	for _, call := range response.ToolCalls {
		if !allowedTool(call.Name) {
			return domain.ProviderResponse{}, domain.ErrProviderInvalidOutput("Nib called a tool unavailable for this request.")
		}
	}
	return response, nil
}
