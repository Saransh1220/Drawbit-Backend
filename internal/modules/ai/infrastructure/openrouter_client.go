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
	provider         string
	endpoint         string
	apiKey           string
	model            string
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
			c.endpoint = endpoint
		}
	}
}

func NewOpenRouterClient(cfg config.AIConfig, opts ...OpenRouterOption) *OpenRouterClient {
	provider := cfg.EffectiveProvider()
	baseURL := cfg.OpenRouterBaseURL
	apiKey := cfg.OpenRouterAPIKey
	model := cfg.OpenRouterModel
	if provider == config.AIProviderGroq {
		baseURL = cfg.GroqBaseURL
		if baseURL == "" {
			baseURL = config.DefaultGroqChatEndpoint
		}
		apiKey = cfg.GroqAPIKey
		model = cfg.GroqModel
		if model == "" {
			model = config.DefaultGroqAIModel
		}
	} else if baseURL == "" {
		baseURL = config.DefaultOpenRouterEndpoint
	}
	jsonMode := cfg.OpenRouterJSONMode
	if jsonMode == "" {
		jsonMode = config.AIJSONModeSchema
	}
	client := &OpenRouterClient{
		provider:         provider,
		endpoint:         baseURL,
		apiKey:           apiKey,
		model:            model,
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
	ToolChoice          string              `json:"tool_choice,omitempty"`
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

type openRouterMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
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
	isStream := emit != nil || emitEvent != nil
	isGroq := c.provider == config.AIProviderGroq
	isGroqGPTOSS := isGroq && strings.HasPrefix(c.model, "openai/gpt-oss-")
	isGroqQwen := isGroq && strings.HasPrefix(c.model, "qwen/")
	hasTools := len(req.Tools) > 0

	var responseFormat map[string]any
	var providerPrefs map[string]any
	var toolDefs []openRouterToolDef
	var toolChoice string
	var parallelTools *bool

	if hasTools {
		toolDefs = make([]openRouterToolDef, 0, len(req.Tools))
		for _, t := range req.Tools {
			toolDefs = append(toolDefs, openRouterToolDef{
				Type: "function",
				Function: openRouterFunction{
					Name:        t.Name,
					Description: t.Description,
					Strict:      !isGroq || isGroqGPTOSS,
					Parameters:  t.Parameters,
				},
			})
		}
		toolChoice = req.ToolChoice
		if toolChoice == "" {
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

	payload := openRouterPayload{
		Model: c.model,
		Messages: []openRouterMessage{
			{Role: "system", Content: req.SystemPrompt},
			{Role: "user", Content: req.UserPrompt},
		},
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
		if !c.reasoningEnabled {
			// Prevent thinking-capable models from spending latency and output budget on hidden reasoning.
			payload.Reasoning = map[string]any{"enabled": false, "exclude": true}
		}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return domain.ProviderResponse{}, domain.ErrProviderError()
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return domain.ProviderResponse{}, domain.ErrProviderError()
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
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
