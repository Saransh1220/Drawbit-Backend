package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/shared/config"
)

// OpenRouterClient calls OpenRouter's non-streaming chat completions API using
// server-owned endpoint, credentials, model, and JSON output configuration.
type OpenRouterClient struct {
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
	baseURL := cfg.OpenRouterBaseURL
	if baseURL == "" {
		baseURL = config.DefaultOpenRouterEndpoint
	}
	jsonMode := cfg.OpenRouterJSONMode
	if jsonMode == "" {
		jsonMode = config.AIJSONModeSchema
	}
	client := &OpenRouterClient{
		endpoint:         baseURL,
		apiKey:           cfg.OpenRouterAPIKey,
		model:            cfg.OpenRouterModel,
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
	Model          string              `json:"model"`
	Messages       []openRouterMessage `json:"messages"`
	MaxTokens      int                 `json:"max_tokens"`
	Temperature    float64             `json:"temperature"`
	Stream         bool                `json:"stream"`
	ResponseFormat map[string]any      `json:"response_format,omitempty"`
	Provider       map[string]any      `json:"provider,omitempty"`
	Reasoning      map[string]any      `json:"reasoning,omitempty"`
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
	return c.request(ctx, req, nil)
}

func (c *OpenRouterClient) Stream(ctx context.Context, req domain.ProviderRequest, emit func(string) error) (domain.ProviderResponse, error) {
	return c.request(ctx, req, emit)
}

func (c *OpenRouterClient) request(ctx context.Context, req domain.ProviderRequest, emit func(string) error) (domain.ProviderResponse, error) {
	responseFormat := map[string]any{"type": "json_object"}
	var providerPrefs map[string]any
	if c.jsonMode == config.AIJSONModeSchema && req.JSONSchema != nil && req.SchemaName != "" {
		responseFormat = map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name":   req.SchemaName,
				"strict": true,
				"schema": req.JSONSchema,
			},
		}
		providerPrefs = map[string]any{"require_parameters": true}
	}

	if req.PlainText {
		responseFormat, providerPrefs = nil, nil
	}
	var reasoning map[string]any
	if !c.reasoningEnabled {
		// Prevent thinking-capable models from spending latency and output budget on hidden reasoning.
		reasoning = map[string]any{"enabled": false, "exclude": true}
	}

	bodyBytes, err := json.Marshal(openRouterPayload{
		Model: c.model,
		Messages: []openRouterMessage{
			{Role: "system", Content: req.SystemPrompt},
			{Role: "user", Content: req.UserPrompt},
		},
		MaxTokens:      req.MaxTokens,
		Temperature:    0.2,
		Stream:         emit != nil,
		ResponseFormat: responseFormat,
		Provider:       providerPrefs,
		Reasoning:      reasoning,
	})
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

	if emit != nil {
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

	if emit != nil && resp.StatusCode == http.StatusOK {
		result, err := readOpenRouterStream(resp.Body, emit)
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
		return domain.ProviderResponse{}, &domain.ProviderError{AppErr: domain.ErrProviderError(), StatusCode: resp.StatusCode}
	}

	if emit != nil {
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

func parseBoundedRetryAfter(value string) time.Duration {
	v := strings.TrimSpace(value)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		if secs > domain.MaxRetryAfterSeconds {
			secs = domain.MaxRetryAfterSeconds
		}
		return time.Duration(secs) * time.Second
	}
	if when, err := http.ParseTime(v); err == nil {
		d := time.Until(when)
		if d <= 0 {
			return 0
		}
		maxD := time.Duration(domain.MaxRetryAfterSeconds) * time.Second
		if d > maxD {
			return maxD
		}
		return d
	}
	return 0
}
