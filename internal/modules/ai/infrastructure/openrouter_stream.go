package infrastructure

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/drawbit/backend/internal/modules/ai/domain"
)

func invalidStreamOutput(reason, message string) error {
	return &domain.ProviderError{AppErr: domain.ErrProviderInvalidOutput(message), Reason: reason}
}

func classifyStreamErrorFrame(rawError json.RawMessage) error {
	var meta struct {
		StatusCode int `json:"status_code"`
		Code       any `json:"code"`
	}
	_ = json.Unmarshal(rawError, &meta)
	statusCode := meta.StatusCode
	if statusCode <= 0 {
		if num, ok := meta.Code.(float64); ok && num >= 100 && num <= 599 {
			statusCode = int(num)
		}
	}
	wrapped, err := json.Marshal(struct {
		Error json.RawMessage `json:"error"`
	}{Error: rawError})
	if err != nil {
		return &domain.ProviderError{AppErr: domain.ErrProviderError(), StatusCode: statusCode, Reason: "upstream_error_frame"}
	}
	reason := classifyUpstreamErrorReason(statusCode, wrapped)
	if statusCode == 0 {
		if strings.HasPrefix(reason, "http_0_") {
			reason = "upstream_error_frame_" + strings.TrimPrefix(reason, "http_0_")
		} else {
			reason = "upstream_error_frame"
		}
	}
	switch statusCode {
	case http.StatusTooManyRequests:
		return &domain.ProviderError{
			AppErr:     domain.ErrRateLimited(domain.CodeProviderQuota, "AI provider quota reached. Please try again shortly."),
			StatusCode: statusCode,
			Reason:     reason,
		}
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return &domain.ProviderError{AppErr: domain.ErrTimeout(), StatusCode: statusCode, Reason: reason}
	default:
		return &domain.ProviderError{AppErr: domain.ErrProviderError(), StatusCode: statusCode, Reason: reason}
	}
}

type toolCallBuilder struct {
	id        string
	name      string
	started   bool
	arguments strings.Builder
}

func readOpenRouterStream(body io.Reader, emit func(string) error) (domain.ProviderResponse, error) {
	return readChatStream(body, func(ev domain.ProviderStreamEvent) error {
		if ev.Kind == "text" {
			return emit(ev.Text)
		}
		return nil
	})
}

func readChatStream(body io.Reader, emit func(domain.ProviderStreamEvent) error) (domain.ProviderResponse, error) {
	// SSE framing and output have separate limits since each token (including reasoning deltas) has a JSON wrapper.
	const maxWireBytes = 4 << 20
	scanner := bufio.NewScanner(io.LimitReader(body, maxWireBytes))
	scanner.Buffer(make([]byte, 4096), domain.MaxProviderBodyBytes)
	var result strings.Builder
	var event []string
	var calls []*toolCallBuilder
	totalBytes := 0
	finishReason := ""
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
				return domain.ProviderResponse{}, invalidStreamOutput("missing_finish", "The AI provider closed the stream before confirming the result.")
			}
			assembled := make([]domain.ToolCall, 0, len(calls))
			for _, tc := range calls {
				if tc == nil {
					continue
				}
				if strings.TrimSpace(tc.name) == "" {
					return domain.ProviderResponse{}, invalidStreamOutput("invalid_tool_call", "The model returned an incomplete action. Try again.")
				}
				assembled = append(assembled, domain.ToolCall{
					ID:        tc.id,
					Name:      tc.name,
					Arguments: tc.arguments.String(),
				})
			}
			if strings.TrimSpace(result.String()) == "" && len(assembled) == 0 {
				return domain.ProviderResponse{}, invalidStreamOutput("empty_result", "The model returned an empty result. Try again.")
			}
			return domain.ProviderResponse{
				Content:      result.String(),
				ToolCalls:    assembled,
				FinishReason: finishReason,
			}, nil
		}
		var chunk struct {
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content   string `json:"content"`
					Refusal   string `json:"refusal"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			return domain.ProviderResponse{}, invalidStreamOutput("invalid_frame", "The AI provider returned an unreadable stream. Try again.")
		}
		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return domain.ProviderResponse{}, classifyStreamErrorFrame(chunk.Error)
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		if choice.Delta.Refusal != "" {
			return domain.ProviderResponse{}, invalidStreamOutput("refused", "The model declined this request. Try rephrasing it.")
		}
		switch choice.FinishReason {
		case "":
		case "stop", "tool_calls":
			finishReason = choice.FinishReason
		case "length":
			return domain.ProviderResponse{}, invalidStreamOutput("length", "Response limit reached. Retry or ask for fewer steps.")
		case "content_filter":
			return domain.ProviderResponse{}, invalidStreamOutput("filtered", "The model blocked this result. Try rephrasing the prompt.")
		default:
			return domain.ProviderResponse{}, invalidStreamOutput("unexpected_finish", "The model stopped before completing the result. Try again.")
		}
		if choice.Delta.Content != "" {
			totalBytes += len(choice.Delta.Content)
			if finished || totalBytes > domain.MaxProviderBodyBytes {
				return domain.ProviderResponse{}, invalidStreamOutput("stream_limit", "The AI output exceeded its limits. Try a shorter request.")
			}
			result.WriteString(choice.Delta.Content)
			if err := emit(domain.ProviderStreamEvent{Kind: "text", Text: choice.Delta.Content}); err != nil {
				return domain.ProviderResponse{}, err
			}
		}
		for _, tc := range choice.Delta.ToolCalls {
			if tc.Index < 0 || tc.Index >= domain.MaxNibToolCalls {
				return domain.ProviderResponse{}, invalidStreamOutput("tool_limit", "The model proposed too many actions in one turn.")
			}
			if finished {
				return domain.ProviderResponse{}, invalidStreamOutput("stream_limit", "The AI output exceeded its limits. Try a shorter request.")
			}
			for len(calls) <= tc.Index {
				calls = append(calls, nil)
			}
			b := calls[tc.Index]
			if b == nil {
				b = &toolCallBuilder{}
				calls[tc.Index] = b
			}
			if tc.ID != "" && b.id == "" {
				b.id = tc.ID
			}
			if tc.Function.Name != "" && b.name == "" {
				b.name = tc.Function.Name
				if !b.started {
					b.started = true
					if err := emit(domain.ProviderStreamEvent{Kind: "tool_start", ToolIndex: tc.Index, ToolName: b.name}); err != nil {
						return domain.ProviderResponse{}, err
					}
				}
			}
			if tc.Function.Arguments != "" {
				totalBytes += len(tc.Function.Arguments)
				if totalBytes > domain.MaxProviderBodyBytes {
					return domain.ProviderResponse{}, invalidStreamOutput("stream_limit", "The AI output exceeded its limits. Try a shorter request.")
				}
				b.arguments.WriteString(tc.Function.Arguments)
			}
		}
		finished = finished || choice.FinishReason == "stop" || choice.FinishReason == "tool_calls"
	}
	return domain.ProviderResponse{}, invalidStreamOutput("missing_terminal", "The model stream ended early. Try again.")
}
