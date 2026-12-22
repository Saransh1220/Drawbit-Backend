package infrastructure

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"

	"github.com/drawbit/backend/internal/modules/ai/domain"
)

func invalidStreamOutput(reason, message string) error {
	return &domain.ProviderError{AppErr: domain.ErrProviderInvalidOutput(message), Reason: reason}
}

func readOpenRouterStream(body io.Reader, emit func(string) error) (domain.ProviderResponse, error) {
	// SSE framing and output have separate limits since each token has a JSON wrapper.
	const maxWireBytes = 2 << 20
	scanner := bufio.NewScanner(io.LimitReader(body, maxWireBytes))
	scanner.Buffer(make([]byte, 4096), domain.MaxProviderBodyBytes)
	var result strings.Builder
	var event []string
	finished := false
	for scanner.Scan() {
		line := scanner.Text()
		if line != "" {
			if value, ok := strings.CutPrefix(line, "data:"); ok {
				event = append(event, strings.TrimPrefix(value, " "))
			}
			continue
		}
		if len(event) == 0 {
			continue
		}
		data := strings.Join(event, "\n")
		event = event[:0]
		if data == "[DONE]" {
			if !finished {
				return domain.ProviderResponse{}, invalidStreamOutput("missing_finish", "OpenRouter closed the stream before confirming the result.")
			}
			if strings.TrimSpace(result.String()) == "" {
				return domain.ProviderResponse{}, invalidStreamOutput("empty_result", "The model returned an empty result. Try again.")
			}
			return domain.ProviderResponse{Content: result.String(), FinishReason: "stop"}, nil
		}
		var chunk struct {
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content string `json:"content"`
					Refusal string `json:"refusal"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			return domain.ProviderResponse{}, invalidStreamOutput("invalid_frame", "OpenRouter returned an unreadable stream. Try again.")
		}
		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return domain.ProviderResponse{}, &domain.ProviderError{AppErr: domain.ErrProviderError(), Reason: "upstream_error_frame"}
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		if choice.Delta.Refusal != "" {
			return domain.ProviderResponse{}, invalidStreamOutput("refused", "The model declined this request. Try rephrasing it.")
		}
		switch choice.FinishReason {
		case "", "stop":
		case "length":
			return domain.ProviderResponse{}, invalidStreamOutput("length", "The model ran out of room. Try asking for fewer steps.")
		case "content_filter":
			return domain.ProviderResponse{}, invalidStreamOutput("filtered", "The model blocked this result. Try rephrasing the prompt.")
		default:
			return domain.ProviderResponse{}, invalidStreamOutput("unexpected_finish", "The model stopped before completing the result. Try again.")
		}
		if choice.Delta.Content != "" {
			if finished || result.Len()+len(choice.Delta.Content) > domain.MaxProviderBodyBytes {
				return domain.ProviderResponse{}, invalidStreamOutput("stream_limit", "The AI output exceeded its limits. Try a shorter request.")
			}
			result.WriteString(choice.Delta.Content)
			if err := emit(choice.Delta.Content); err != nil {
				return domain.ProviderResponse{}, err
			}
		}
		finished = finished || choice.FinishReason == "stop"
	}
	return domain.ProviderResponse{}, invalidStreamOutput("missing_terminal", "The model stream ended early. Try again.")
}
