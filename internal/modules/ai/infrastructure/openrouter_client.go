package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/shared/config"
)

// OpenRouterClient calls OpenRouter or Groq's OpenAI-compatible chat completions API
// using server-owned endpoint, credentials, model, and JSON output configuration.
type OpenRouterClient struct {
	cfg              config.AIConfig
	endpointOverride string
	jsonMode         string
	reasoningEnabled bool
	httpClient       *http.Client
}

type OpenRouterOption func(*OpenRouterClient)

func WithHTTPClient(client *http.Client) OpenRouterOption {
	return func(c *OpenRouterClient) {
		if client != nil {
			c.httpClient = client
		}
	}
}

// WithEndpoint is intended for httptest servers in unit tests.
func WithEndpoint(endpoint string) OpenRouterOption {
	return func(c *OpenRouterClient) {
		if strings.TrimSpace(endpoint) != "" {
			c.endpointOverride = endpoint
		}
	}
}

func NewOpenRouterClient(cfg config.AIConfig, opts ...OpenRouterOption) *OpenRouterClient {
	jsonMode := cfg.OpenRouterJSONMode
	if jsonMode == "" {
		jsonMode = config.AIJSONModeSchema
	}
	client := &OpenRouterClient{
		cfg:              cfg,
		jsonMode:         jsonMode,
		reasoningEnabled: cfg.ReasoningEnabled,
		httpClient: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	for _, opt := range opts {
		opt(client)
	}
	// Guarantee redirects remain disabled even if a caller supplied a custom client.
	clone := *client.httpClient
	clone.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	client.httpClient = &clone
	return client
}

type openRouterPayload struct {
	Model               string              `json:"model"`
	Messages            []openRouterMessage `json:"messages"`
	MaxTokens           int                 `json:"max_tokens,omitempty"`
	MaxCompletionTokens int                 `json:"max_completion_tokens,omitempty"`
	Temperature         float64             `json:"temperature"`
	Stream              bool                `json:"stream"`
	ResponseFormat      map[string]any      `json:"response_format,omitempty"`
	Tools               []openRouterToolDef `json:"tools,omitempty"`
	ToolChoice          any                 `json:"tool_choice,omitempty"`
	ParallelToolCalls   *bool               `json:"parallel_tool_calls,omitempty"`
	Provider            map[string]any      `json:"provider,omitempty"`
	Reasoning           map[string]any      `json:"reasoning,omitempty"`
	ReasoningEffort     string              `json:"reasoning_effort,omitempty"`
	ReasoningFormat     string              `json:"reasoning_format,omitempty"`
	IncludeReasoning    *bool               `json:"include_reasoning,omitempty"`
}

type openRouterToolDef struct {
	Type     string             `json:"type"`
	Function openRouterFunction `json:"function"`
}

type openRouterFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Strict      bool           `json:"strict,omitempty"`
	Parameters  map[string]any `json:"parameters"`
}

type openRouterMsgToolCall struct {
	ID       string                  `json:"id"`
	Type     string                  `json:"type"`
	Function openRouterMsgToolCallFn `json:"function"`
}

type openRouterMsgToolCallFn struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openRouterMessage struct {
	Role       string                  `json:"role"`
	Content    any                     `json:"content"`
	ToolCalls  []openRouterMsgToolCall `json:"tool_calls,omitempty"`
	ToolCallID string                  `json:"tool_call_id,omitempty"`
}

type openRouterResponse struct {
	Error *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content string `json:"content"`
			Refusal string `json:"refusal"`
		} `json:"message"`
	} `json:"choices"`
}

func (c *OpenRouterClient) Generate(ctx context.Context, req domain.ProviderRequest) (domain.ProviderResponse, error) {
	return c.request(ctx, req, nil, nil)
}

func (c *OpenRouterClient) Stream(ctx context.Context, req domain.ProviderRequest, emit func(string) error) (domain.ProviderResponse, error) {
	return c.request(ctx, req, emit, nil)
}

func (c *OpenRouterClient) StreamTools(ctx context.Context, req domain.ProviderRequest, emit func(domain.ProviderStreamEvent) error) (domain.ProviderResponse, error) {
	return c.request(ctx, req, nil, emit)
}

func (c *OpenRouterClient) request(ctx context.Context, req domain.ProviderRequest, emit func(string) error, emitEvent func(domain.ProviderStreamEvent) error) (domain.ProviderResponse, error) {
	provider := req.Provider
	if provider == "" {
		provider = c.cfg.EffectiveProvider()
	}
	model := req.Model
	if model == "" {
		model = c.cfg.ChatModel(provider)
	}
	var endpoint, apiKey string
	switch provider {
	case config.AIProviderOpenRouter:
		endpoint, apiKey = c.cfg.OpenRouterBaseURL, c.cfg.OpenRouterAPIKey
		if endpoint == "" {
			endpoint = config.DefaultOpenRouterEndpoint
		}
	case config.AIProviderGroq:
		endpoint, apiKey = c.cfg.GroqBaseURL, c.cfg.GroqAPIKey
		if endpoint == "" {
			endpoint = config.DefaultGroqChatEndpoint
		}
	default:
		return domain.ProviderResponse{}, domain.ErrProviderError()
	}
	if c.endpointOverride != "" {
		endpoint = c.endpointOverride
	}

	isStream := emit != nil || emitEvent != nil
	isGroq := provider == config.AIProviderGroq
	isGroqGPTOSS := isGroq && strings.HasPrefix(model, "openai/gpt-oss-")
	isGroqQwen := isGroq && strings.HasPrefix(model, "qwen/")
	hasTools := len(req.Tools) > 0

	var responseFormat map[string]any
	var providerPrefs map[string]any
	var toolDefs []openRouterToolDef
	var toolChoice any
	var parallelTools *bool

	if hasTools {
		toolDefs = make([]openRouterToolDef, 0, len(req.Tools))
		for _, t := range req.Tools {
			toolDefs = append(toolDefs, openRouterToolDef{
				Type: "function",
				Function: openRouterFunction{
					Name:        t.Name,
					Description: t.Description,
					Strict:      !isGroq,
					Parameters:  t.Parameters,
				},
			})
		}
		if strings.TrimSpace(req.ForcedToolName) != "" {
			toolChoice = map[string]any{
				"type":     "function",
				"function": map[string]any{"name": strings.TrimSpace(req.ForcedToolName)},
			}
		} else if req.ToolChoice != "" {
			toolChoice = req.ToolChoice
		} else {
			toolChoice = "auto"
		}
		if isGroq {
			allowParallel := !isGroqGPTOSS
			parallelTools = &allowParallel
		} else {
			providerPrefs = map[string]any{"require_parameters": true}
		}
	} else {
		responseFormat = map[string]any{"type": "json_object"}
		if c.jsonMode == config.AIJSONModeSchema && req.JSONSchema != nil && req.SchemaName != "" {
			strict := true
			if isGroq {
				strict = isGroqGPTOSS
			} else {
				providerPrefs = map[string]any{"require_parameters": true}
			}
			responseFormat = map[string]any{
				"type": "json_schema",
				"json_schema": map[string]any{
					"name":   req.SchemaName,
					"strict": strict,
					"schema": req.JSONSchema,
				},
			}
		}
		if req.PlainText {
			responseFormat, providerPrefs = nil, nil
		}
	}

	messages := []openRouterMessage{
		{Role: "system", Content: req.SystemPrompt},
		{Role: "user", Content: req.UserPrompt},
	}
	if len(req.Messages) > 0 {
		messages = make([]openRouterMessage, 0, len(req.Messages))
		for _, m := range req.Messages {
			msg := openRouterMessage{
				Role:       m.Role,
				Content:    m.Content,
				ToolCallID: m.ToolCallID,
			}
			if m.Role == "assistant" && len(m.ToolCalls) > 0 {
				if m.Content == "" {
					msg.Content = nil
				}
				msg.ToolCalls = make([]openRouterMsgToolCall, 0, len(m.ToolCalls))
				for _, tc := range m.ToolCalls {
					msg.ToolCalls = append(msg.ToolCalls, openRouterMsgToolCall{
						ID:   tc.ID,
						Type: "function",
						Function: openRouterMsgToolCallFn{
							Name:      tc.Name,
							Arguments: tc.Arguments,
						},
					})
				}
			}
			messages = append(messages, msg)
		}
	}

	payload := openRouterPayload{
		Model:             model,
		Messages:          messages,
		Temperature:       0.2,
		Stream:            isStream,
		ResponseFormat:    responseFormat,
		Tools:             toolDefs,
		ToolChoice:        toolChoice,
		ParallelToolCalls: parallelTools,
		Provider:          providerPrefs,
	}
	if isGroq {
		payload.MaxCompletionTokens = req.MaxTokens
		if isGroqGPTOSS {
			// Medium effort avoids rushed topology mistakes (like chaining fan-out services) while staying fast.
			includeReasoning := false
			payload.ReasoningEffort = "medium"
			payload.IncludeReasoning = &includeReasoning
		} else if isGroqQwen && (hasTools || responseFormat != nil) {
			// Qwen rejects raw <think> tags when tools or JSON mode are active.
			payload.ReasoningFormat = "parsed"
		}
	} else {
		payload.MaxTokens = req.MaxTokens
		if !c.reasoningEnabled && !omitsOpenRouterReasoningParam(model) {
			// Prevent thinking-capable models from spending latency and output budget on hidden reasoning.
			payload.Reasoning = map[string]any{"enabled": false, "exclude": true}
		}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return domain.ProviderResponse{}, domain.ErrProviderError()
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return domain.ProviderResponse{}, domain.ErrProviderError()
	}
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	if isStream {
		httpReq.Header.Set("Accept", "text/event-stream")
	}
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return domain.ProviderResponse{}, domain.ErrTimeout()
		}
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return domain.ProviderResponse{}, context.Canceled
		}
		return domain.ProviderResponse{}, &domain.ProviderError{AppErr: domain.ErrProviderError()}
	}
	defer resp.Body.Close()

	if isStream && resp.StatusCode == http.StatusOK {
		var result domain.ProviderResponse
		if emitEvent != nil {
			result, err = readChatStream(resp.Body, emitEvent)
		} else {
			result, err = readOpenRouterStream(resp.Body, emit)
		}
		if ctx.Err() != nil {
			return domain.ProviderResponse{}, ctx.Err()
		}
		return result, err
	}

	limited := io.LimitReader(resp.Body, domain.MaxProviderBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return domain.ProviderResponse{}, domain.ErrTimeout()
		}
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return domain.ProviderResponse{}, context.Canceled
		}
		return domain.ProviderResponse{}, &domain.ProviderError{AppErr: domain.ErrProviderError(), StatusCode: resp.StatusCode}
	}
	if len(raw) > domain.MaxProviderBodyBytes {
		return domain.ProviderResponse{}, &domain.ProviderError{
			AppErr:     domain.ErrProviderInvalidOutput("The AI provider response exceeded the size limit."),
			StatusCode: resp.StatusCode,
		}
	}

	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return domain.ProviderResponse{}, &domain.ProviderError{
			AppErr:     domain.ErrRateLimited(domain.CodeProviderQuota, "AI provider quota reached. Please try again shortly."),
			RetryAfter: parseBoundedRetryAfter(resp.Header.Get("Retry-After")),
			StatusCode: resp.StatusCode,
		}
	case resp.StatusCode == http.StatusRequestEntityTooLarge:
		reason := classifyUpstreamErrorReason(resp.StatusCode, raw)
		appErr := domain.ErrProviderInvalidOutput("The request exceeded the AI provider size limit. Try shortening your note.")
		if strings.Contains(reason, "rate_limit") || strings.Contains(reason, "tokens_per_minute") {
			appErr = domain.ErrRateLimited(domain.CodeProviderQuota, "AI provider token limit reached for this request. Please try again shortly.")
		}
		return domain.ProviderResponse{}, &domain.ProviderError{
			AppErr:     appErr,
			StatusCode: resp.StatusCode,
			Reason:     reason,
		}
	case resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusGatewayTimeout:
		return domain.ProviderResponse{}, &domain.ProviderError{AppErr: domain.ErrTimeout(), StatusCode: resp.StatusCode}
	case resp.StatusCode >= 300:
		return domain.ProviderResponse{}, &domain.ProviderError{
			AppErr:     domain.ErrProviderError(),
			StatusCode: resp.StatusCode,
			Reason:     classifyUpstreamErrorReason(resp.StatusCode, raw),
		}
	}

	if isStream {
		return domain.ProviderResponse{}, domain.ErrProviderError()
	}

	var parsed openRouterResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return domain.ProviderResponse{StatusCode: resp.StatusCode}, &domain.ProviderError{
			AppErr:     domain.ErrProviderInvalidOutput("The AI provider returned malformed JSON."),
			StatusCode: resp.StatusCode,
		}
	}
	if parsed.Error != nil {
		return domain.ProviderResponse{StatusCode: resp.StatusCode}, &domain.ProviderError{
			AppErr:     domain.ErrProviderError(),
			StatusCode: resp.StatusCode,
		}
	}
	if len(parsed.Choices) == 0 {
		return domain.ProviderResponse{StatusCode: resp.StatusCode}, &domain.ProviderError{
			AppErr:     domain.ErrProviderInvalidOutput("The AI provider returned no output choices."),
			StatusCode: resp.StatusCode,
		}
	}
	choice := parsed.Choices[0]
	if strings.TrimSpace(choice.Message.Refusal) != "" {
		return domain.ProviderResponse{StatusCode: resp.StatusCode}, &domain.ProviderError{
			AppErr:     domain.ErrProviderInvalidOutput("The AI provider declined this request."),
			StatusCode: resp.StatusCode,
		}
	}
	if choice.FinishReason == "length" {
		return domain.ProviderResponse{StatusCode: resp.StatusCode}, &domain.ProviderError{
			AppErr:     domain.ErrProviderInvalidOutput("The AI output was truncated before completing. Try a simpler prompt."),
			StatusCode: resp.StatusCode,
		}
	}
	content := strings.TrimSpace(choice.Message.Content)
	if content == "" {
		return domain.ProviderResponse{StatusCode: resp.StatusCode}, &domain.ProviderError{
			AppErr:     domain.ErrProviderInvalidOutput("The AI provider returned empty content."),
			StatusCode: resp.StatusCode,
		}
	}
	return domain.ProviderResponse{
		Content:      content,
		FinishReason: choice.FinishReason,
		StatusCode:   resp.StatusCode,
	}, nil
}

// omitsOpenRouterReasoningParam returns true for non-reasoning OpenAI models
// that OpenRouter rejects during provider.require_parameters filtering if
// a reasoning object is included in the request body.
func omitsOpenRouterReasoningParam(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(m, "openai/gpt-4") || strings.HasPrefix(m, "openai/gpt-3.5")
}

// classifyUpstreamErrorReason returns a bounded allowlisted diagnostic tag for backend logs
// without ever leaking raw upstream error messages, payloads, or secrets.
func classifyUpstreamErrorReason(statusCode int, raw []byte) string {
	base := fmt.Sprintf("http_%d", statusCode)
	var parsed struct {
		Error *struct {
			Code any    `json:"code"`
			Type string `json:"type"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &parsed) != nil || parsed.Error == nil {
		return base
	}
	candidate := ""
	if s, ok := parsed.Error.Code.(string); ok && s != "" {
		candidate = s
	} else if parsed.Error.Type != "" {
		candidate = parsed.Error.Type
	}
	switch strings.ToLower(strings.TrimSpace(candidate)) {
	case "tool_use_failed",
		"json_validate_failed",
		"invalid_json_schema",
		"invalid_request_error",
		"context_length_exceeded",
		"rate_limit_exceeded",
		"tokens_per_minute",
		"model_not_found",
		"not_found_error",
		"server_error",
		"service_unavailable":
		return base + "_" + strings.ToLower(strings.TrimSpace(candidate))
	default:
		return base
	}
}
