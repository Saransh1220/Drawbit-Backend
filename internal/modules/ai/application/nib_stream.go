package application

import (
	"context"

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

	_ = emit(StreamUpdate{Event: "status", Status: "thinking"})

	lastStatus := "thinking"
	return generator.StreamTools(ctx, req, func(ev domain.ProviderStreamEvent) error {
		switch ev.Kind {
		case "tool_start":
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
}
