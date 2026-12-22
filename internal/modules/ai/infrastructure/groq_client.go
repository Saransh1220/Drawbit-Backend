package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"

	"github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/shared/config"
)

const groqDomainPrompt = "Drawbit, diagram, flowchart, Mermaid, sketch, API gateway, microservice, Redis, PostgreSQL, webhook, OAuth, JWT, WebSocket, Docker, Kubernetes, node, edge, arrow."

// GroqClient calls Groq's Whisper transcription endpoint using server-owned
// URL, credentials, model, response format, temperature, and filename.
type GroqClient struct {
	endpoint   string
	apiKey     string
	model      string
	httpClient *http.Client
}

type GroqOption func(*GroqClient)

func WithGroqHTTPClient(client *http.Client) GroqOption {
	return func(c *GroqClient) {
		if client != nil {
			c.httpClient = client
		}
	}
}

// WithGroqEndpoint is intended for httptest servers in unit tests.
func WithGroqEndpoint(endpoint string) GroqOption {
	return func(c *GroqClient) {
		if strings.TrimSpace(endpoint) != "" {
			c.endpoint = endpoint
		}
	}
}

func NewGroqClient(cfg config.STTConfig, opts ...GroqOption) *GroqClient {
	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = config.DefaultGroqSTTEndpoint
	}
	model := cfg.Model
	if model == "" {
		model = config.DefaultGroqSTTModel
	}
	client := &GroqClient{
		endpoint: endpoint,
		apiKey:   cfg.GroqAPIKey,
		model:    model,
		httpClient: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	for _, opt := range opts {
		opt(client)
	}
	clone := *client.httpClient
	clone.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	client.httpClient = &clone
	return client
}

type groqTranscriptionResponse struct {
	Text  string `json:"text"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error,omitempty"`
}

func (c *GroqClient) Transcribe(ctx context.Context, req domain.TranscribeRequest) (domain.TranscribeResponse, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	// Server-owned filename derived solely from sniffed format to prevent injection.
	filename := "audio" + req.Format.Extension
	partHeader := make(textproto.MIMEHeader)
	partHeader.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
	partHeader.Set("Content-Type", req.Format.MimeType)
	filePart, err := writer.CreatePart(partHeader)
	if err != nil {
		return domain.TranscribeResponse{}, domain.ErrProviderError()
	}
	if _, err := filePart.Write(req.Audio); err != nil {
		return domain.TranscribeResponse{}, domain.ErrProviderError()
	}

	if err := writer.WriteField("model", c.model); err != nil {
		return domain.TranscribeResponse{}, domain.ErrProviderError()
	}
	if err := writer.WriteField("response_format", "json"); err != nil {
		return domain.TranscribeResponse{}, domain.ErrProviderError()
	}
	if err := writer.WriteField("temperature", "0"); err != nil {
		return domain.TranscribeResponse{}, domain.ErrProviderError()
	}
	if req.Language == "" || req.Language == "en" {
		if err := writer.WriteField("prompt", groqDomainPrompt); err != nil {
			return domain.TranscribeResponse{}, domain.ErrProviderError()
		}
	}
	if req.Language != "" {
		if err := writer.WriteField("language", req.Language); err != nil {
			return domain.TranscribeResponse{}, domain.ErrProviderError()
		}
	}
	if err := writer.Close(); err != nil {
		return domain.TranscribeResponse{}, domain.ErrProviderError()
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, &body)
	if err != nil {
		return domain.TranscribeResponse{}, domain.ErrProviderError()
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	httpReq.Header.Set("Content-Type", writer.FormDataContentType())
	httpReq.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return domain.TranscribeResponse{}, domain.ErrTimeout()
		}
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return domain.TranscribeResponse{}, context.Canceled
		}
		return domain.TranscribeResponse{}, &domain.ProviderError{AppErr: domain.ErrProviderError()}
	}
	defer resp.Body.Close()

	limited := io.LimitReader(resp.Body, domain.MaxSTTProviderBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return domain.TranscribeResponse{}, domain.ErrTimeout()
		}
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return domain.TranscribeResponse{}, context.Canceled
		}
		return domain.TranscribeResponse{}, &domain.ProviderError{AppErr: domain.ErrProviderError(), StatusCode: resp.StatusCode}
	}
	if len(raw) > domain.MaxSTTProviderBodyBytes {
		return domain.TranscribeResponse{}, &domain.ProviderError{
			AppErr:     domain.ErrProviderInvalidOutput("The transcription response exceeded the size limit."),
			StatusCode: resp.StatusCode,
		}
	}

	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return domain.TranscribeResponse{}, &domain.ProviderError{
			AppErr:     domain.ErrRateLimited(domain.CodeProviderQuota, "Voice transcription quota reached. Please try again shortly."),
			RetryAfter: parseBoundedRetryAfter(resp.Header.Get("Retry-After")),
			StatusCode: resp.StatusCode,
		}
	case resp.StatusCode == http.StatusRequestEntityTooLarge:
		return domain.TranscribeResponse{}, &domain.ProviderError{AppErr: domain.ErrAudioTooLarge(), StatusCode: resp.StatusCode}
	case resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusGatewayTimeout:
		return domain.TranscribeResponse{}, &domain.ProviderError{AppErr: domain.ErrTimeout(), StatusCode: resp.StatusCode}
	case resp.StatusCode >= 300:
		return domain.TranscribeResponse{}, &domain.ProviderError{AppErr: domain.ErrProviderError(), StatusCode: resp.StatusCode}
	}

	var parsed groqTranscriptionResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return domain.TranscribeResponse{}, &domain.ProviderError{
			AppErr:     domain.ErrProviderInvalidOutput("The transcription service returned malformed JSON."),
			StatusCode: resp.StatusCode,
		}
	}
	if parsed.Error != nil {
		return domain.TranscribeResponse{}, &domain.ProviderError{
			AppErr:     domain.ErrProviderError(),
			StatusCode: resp.StatusCode,
		}
	}
	return domain.TranscribeResponse{
		Text:     domain.SanitizeTranscript(parsed.Text),
		Language: req.Language,
	}, nil
}
