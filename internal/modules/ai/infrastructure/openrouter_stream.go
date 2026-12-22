package infrastructure

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"

	"github.com/drawbit/backend/internal/modules/ai/domain"
)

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
			if !finished || strings.TrimSpace(result.String()) == "" {
				break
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
		if json.Unmarshal([]byte(data), &chunk) != nil || (len(chunk.Error) > 0 && string(chunk.Error) != "null") {
			return domain.ProviderResponse{}, domain.ErrProviderError()
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		if choice.Delta.Refusal != "" || (choice.FinishReason != "" && choice.FinishReason != "stop") {
			return domain.ProviderResponse{}, domain.ErrProviderInvalidOutput("The AI could not complete the response.")
		}
		if choice.Delta.Content != "" {
			if finished || result.Len()+len(choice.Delta.Content) > domain.MaxProviderBodyBytes {
				return domain.ProviderResponse{}, domain.ErrProviderInvalidOutput("The AI output exceeded its limits.")
			}
			result.WriteString(choice.Delta.Content)
			if err := emit(choice.Delta.Content); err != nil {
				return domain.ProviderResponse{}, err
			}
		}
		finished = finished || choice.FinishReason == "stop"
	}
	return domain.ProviderResponse{}, domain.ErrProviderInvalidOutput("The AI stream ended before completing.")
}
