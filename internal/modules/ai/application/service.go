package application

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/shared/config"
	appErrors "github.com/drawbit/backend/pkg/errors"
)

// Generator abstracts the outbound AI provider call (OpenRouter in production, fake in tests).
type Generator interface {
	Generate(ctx context.Context, req domain.ProviderRequest) (domain.ProviderResponse, error)
}

// Store owns PostgreSQL entitlement, lazy UTC month rollover, credit reservation/debit,
// idempotent request records, and encrypted replay payloads.
type Store interface {
	Admit(ctx context.Context, userID string, req domain.GenerateRequest, fingerprint [32]byte, monthlyCredits int, now time.Time) (domain.AdmissionResult, error)
	Complete(ctx context.Context, userID, requestID, admissionMonth string, monthlyCredits int, response domain.GenerateResponse, now time.Time) (domain.CreditState, error)
	Fail(ctx context.Context, userID, requestID, errorCode string, now time.Time) error
}

// Limiter owns distributed rate limiting and concurrency admission via Redis.
type Limiter interface {
	Acquire(ctx context.Context, userID string) (release func(), retryAfter time.Duration, err error)
}

type GenerateOutcome struct {
	Response   domain.GenerateResponse
	RetryAfter time.Duration
	Replay     bool
}

type Service struct {
	cfg       config.AIConfig
	monthly   int
	generator Generator
	store     Store
	limiter   Limiter
	catalog   *catalogCache
	logger    *slog.Logger
	now       func() time.Time
}

type Option func(*Service)

func WithCatalogProvider(provider CatalogProvider) Option {
	return func(s *Service) {
		if provider != nil {
			s.catalog = newCatalogCache(provider, s.now)
		}
	}
}

func WithClock(clock func() time.Time) Option {
	return func(s *Service) {
		if clock != nil {
			s.now = clock
		}
	}
}

func WithLogger(logger *slog.Logger) Option {
	return func(s *Service) {
		if logger != nil {
			s.logger = logger
		}
	}
}

func NewService(cfg config.AIConfig, monthlyCredits int, generator Generator, store Store, limiter Limiter, opts ...Option) *Service {
	s := &Service{
		cfg:       cfg,
		monthly:   monthlyCredits,
		generator: generator,
		store:     store,
		limiter:   limiter,
		logger:    slog.Default(),
		now:       func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *Service) Enabled() bool {
	return s != nil && s.cfg.Enabled && s.generator != nil && s.store != nil && s.limiter != nil
}

func (s *Service) NibEnabled() bool {
	return s.Enabled() && s.cfg.NibEnabled
}

func (s *Service) PlaygroundEnabled() bool {
	return s.NibEnabled() && s.cfg.PlaygroundEnabled
}

func (s *Service) InterviewEnabled() bool {
	return s.Enabled() && s.cfg.InterviewEnabled
}

func (s *Service) ProviderName() string {
	if !s.Enabled() {
		return ""
	}
	return s.cfg.ResolveWorkflow(s.cfg.Canvas).Provider
}

func (s *Service) PlaygroundProviderName() string {
	if !s.PlaygroundEnabled() {
		return ""
	}
	return s.cfg.ResolveWorkflow(s.cfg.Playground).Provider
}

func (s *Service) Generate(ctx context.Context, userID string, rawReq domain.GenerateRequest) (GenerateOutcome, error) {
	if rawReq.Mode == domain.ModeNib {
		return GenerateOutcome{}, domain.ErrInvalidRequest("Nib mode requires the streaming endpoint.")
	}
	return s.generate(ctx, userID, rawReq, nil)
}

func (s *Service) generate(ctx context.Context, userID string, rawReq domain.GenerateRequest, emit func(StreamUpdate) error) (GenerateOutcome, error) {
	started := s.now()
	if !s.cfg.Enabled || s.generator == nil || s.store == nil || s.limiter == nil {
		return GenerateOutcome{}, domain.ErrDisabled()
	}
	if userID == "" {
		return GenerateOutcome{}, appErrors.NewUnauthorized("Authentication is required.")
	}

	if rawReq.Mode == domain.ModeNib && !s.NibEnabled() {
		return GenerateOutcome{}, domain.ErrDisabled()
	}
	if rawReq.Mode == domain.ModeNib && rawReq.NibIntent == domain.NibIntentPlayground && !s.PlaygroundEnabled() {
		return GenerateOutcome{}, domain.ErrDisabled()
	}
	if rawReq.SelectionEdit && (emit == nil || rawReq.Mode != domain.ModeNodeDocs) {
		return GenerateOutcome{}, domain.ErrInvalidRequest("Selection edits require a canvas stream.")
	}
	if rawReq.DetailedNote && (emit == nil || rawReq.Mode != domain.ModeNodeDocs || rawReq.SelectionEdit) {
		return GenerateOutcome{}, domain.ErrInvalidRequest("Detailed notes require a node documentation stream.")
	}
	req, err := domain.ValidateRequest(rawReq)
	if err != nil {
		s.logOutcome(rawReq.RequestID, rawReq, started, "invalid_request", 400, false, false, nil)
		return GenerateOutcome{}, err
	}

	workflow := s.generationWorkflow(req)
	deadlineCtx, cancelDeadline := context.WithTimeout(ctx, workflow.deadline)
	defer cancelDeadline()

	streamer, streamSupported := s.generator.(streamingGenerator)
	if emit != nil && req.Mode == domain.ModeNib {
		if _, ok := s.generator.(toolStreamingGenerator); !ok {
			return GenerateOutcome{}, domain.ErrDisabled()
		}
	} else if emit != nil && !streamSupported {
		return GenerateOutcome{}, domain.ErrDisabled()
	}
	fp := req.Fingerprint()
	if req.SelectionEdit {
		fp = sha256.Sum256(append([]byte("label-edit:"), fp[:]...))
	}
	if req.DetailedNote {
		fp = sha256.Sum256(append([]byte("detailed-note:v1:"), fp[:]...))
	}
	if req.Mode == domain.ModeNib {
		fp = sha256.Sum256(append([]byte("nib:v1:"), fp[:]...))
	}
	if emit != nil {
		fp = sha256.Sum256(append([]byte("canvas-stream:v1:"), fp[:]...))
	}
	admission, err := s.store.Admit(deadlineCtx, userID, req, fp, s.monthly, s.now())
	if err != nil {
		s.logOutcome(req.RequestID, req, started, errorCode(err), errorStatus(err), false, false, nil)
		return GenerateOutcome{}, err
	}

	if admission.Outcome == domain.AdmissionReplay && admission.ReplayResponse != nil {
		resp := *admission.ReplayResponse
		resp.CreditsRemaining = admission.Credits.Remaining
		resp.CreditsLimit = admission.Credits.Limit
		resp.CreditsResetAt = creditResetPtr(admission.Credits.ResetAt)
		s.logOutcome(req.RequestID, req, started, "replay", http.StatusOK, false, true, nil)
		return GenerateOutcome{Response: resp, Replay: true}, nil
	}

	release, retryAfter, err := s.limiter.Acquire(deadlineCtx, userID)
	if err != nil {
		s.failBestEffort(userID, req.RequestID, errorCode(err))
		rateLimited := errorStatus(err) == http.StatusTooManyRequests
		s.logOutcome(req.RequestID, req, started, errorCode(err), errorStatus(err), rateLimited, false, nil)
		return GenerateOutcome{RetryAfter: retryAfter}, err
	}
	defer release()

	systemPrompt, userPrompt := buildPrompts(req)
	schemaName, jsonSchema := schemaForMode(req.Mode)

	providerCtx, cancelProvider := context.WithTimeout(deadlineCtx, workflow.Timeout)
	defer cancelProvider()

	providerRequest := domain.ProviderRequest{
		Mode:         req.Mode,
		Provider:     workflow.Provider,
		Model:        workflow.Model,
		SystemPrompt: systemPrompt,
		UserPrompt:   userPrompt,
		MaxTokens:    workflow.MaxTokens,
		SchemaName:   schemaName,
		JSONSchema:   jsonSchema,
	}
	var catalogIdx *CatalogIndex
	var providerResp domain.ProviderResponse
	if emit == nil {
		providerResp, err = s.generator.Generate(providerCtx, providerRequest)
	} else if req.Mode == domain.ModeNib {
		toolGen := s.generator.(toolStreamingGenerator)
		catalogIdx = s.catalog.Get(providerCtx)
		providerResp, err = streamNib(providerCtx, toolGen, providerRequest, req, catalogIdx, emit)
	} else {
		providerResp, err = streamProvider(providerCtx, streamer, providerRequest, req, emit)
	}
	if err != nil {
		mappedErr, retry := mapProviderError(err, deadlineCtx.Err())
		var providerErr *domain.ProviderError
		if errors.As(err, &providerErr) && providerErr.Reason != "" {
			s.logger.Info("ai_stream_provider_failure", "request_id", req.RequestID, "reason", providerErr.Reason)
		}
		s.failBestEffort(userID, req.RequestID, errorCode(mappedErr))
		s.logOutcome(req.RequestID, req, started, errorCode(mappedErr), errorStatus(mappedErr), errorStatus(mappedErr) == http.StatusTooManyRequests, false, &workflow)
		return GenerateOutcome{RetryAfter: retry}, mappedErr
	}

	var compStats ComponentResolutionStats
	var validated domain.GenerateResponse
	if emit != nil && req.Mode == domain.ModeNib {
		validated.RequestID = req.RequestID
		validated.Nib, err = domain.CompleteNibToolTurn(req, providerResp.Content, providerResp.ToolCalls)
		if err == nil {
			compStats = canonicalizeNibComponents(validated.Nib, catalogIdx)
		}
	} else if emit != nil && req.Mode == domain.ModeDiagram {
		validated.RequestID = req.RequestID
		validated.Flow, err = completeFlow(providerResp.Content)
	} else if req.SelectionEdit {
		validated.RequestID = req.RequestID
		validated.Edits, err = completeLabelEdits(req, providerResp.Content)
	} else if emit != nil && req.Mode == domain.ModeNodeDocs {
		validated.RequestID = req.RequestID
		if req.DetailedNote {
			validated.Markdown, err = domain.ValidateMarkdown(providerResp.Content)
		} else {
			validated.Answer, err = domain.ValidateAnswer(providerResp.Content)
		}
	} else {
		validated, err = domain.ValidateAndBuildResponse(req, providerResp.Content)
	}
	validated.MetadataOnly = emit != nil
	if err != nil {
		s.failBestEffort(userID, req.RequestID, errorCode(err))
		s.logOutcome(req.RequestID, req, started, errorCode(err), errorStatus(err), false, false, &workflow)
		return GenerateOutcome{}, err
	}

	// Never debit credits if the request was canceled or exceeded its deadline before commit.
	if err := deadlineCtx.Err(); err != nil {
		finalErr := domain.ErrTimeout()
		if errors.Is(err, context.Canceled) {
			finalErr = domain.NewError(http.StatusRequestTimeout, "AI_CANCELED", "The AI request was canceled.")
		}
		s.failBestEffort(userID, req.RequestID, errorCode(finalErr))
		s.logOutcome(req.RequestID, req, started, errorCode(finalErr), errorStatus(finalErr), false, false, &workflow)
		return GenerateOutcome{}, finalErr
	}

	// Reserve a short bounded window to finalize the debit cleanly inside the server deadline.
	finalizeCtx, cancelFinalize := context.WithTimeout(deadlineCtx, 4*time.Second)
	defer cancelFinalize()

	credits, err := s.store.Complete(finalizeCtx, userID, req.RequestID, admission.AdmissionMonth, s.monthly, validated, s.now())
	if err != nil {
		s.failBestEffort(userID, req.RequestID, errorCode(err))
		s.logOutcome(req.RequestID, req, started, errorCode(err), errorStatus(err), false, false, &workflow)
		return GenerateOutcome{}, err
	}

	validated.CreditsRemaining = credits.Remaining
	validated.CreditsLimit = credits.Limit
	validated.CreditsResetAt = creditResetPtr(credits.ResetAt)
	s.logOutcome(req.RequestID, req, started, "completed", http.StatusOK, false, false, &workflow, compStats)
	return GenerateOutcome{Response: validated}, nil
}

func creditResetPtr(ts time.Time) *time.Time {
	if ts.IsZero() {
		return nil
	}
	u := ts.UTC()
	return &u
}

func (s *Service) failBestEffort(userID, requestID, code string) {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.store.Fail(cleanupCtx, userID, requestID, code, s.now()); err != nil {
		s.logger.Warn("ai_request_cleanup_failed", "request_id", requestID, "error_code", code)
	}
}

func (s *Service) maxTokensForMode(mode domain.Mode, provider string) int {
	switch mode {
	case domain.ModeSketch:
		return s.cfg.MaxOutputTokensSketch
	case domain.ModeNodeDocs:
		return s.cfg.MaxOutputTokensNodeDocs
	case domain.ModeNib:
		if provider == config.AIProviderGroq {
			if s.cfg.MaxOutputTokensNodeDocs < 4096 {
				return 4096
			}
			return s.cfg.MaxOutputTokensNodeDocs
		}
		// Reasoning-enabled OpenRouter models share max_tokens between hidden thinking and JSON output.
		if s.cfg.ReasoningEnabled && s.cfg.MaxOutputTokensNodeDocs < 8192 {
			return 8192
		}
		return s.cfg.MaxOutputTokensNodeDocs
	default:
		return s.cfg.MaxOutputTokensDiagram
	}
}

func mapProviderError(err error, parentErr error) (error, time.Duration) {
	if errors.Is(parentErr, context.Canceled) || errors.Is(err, context.Canceled) {
		return domain.NewError(http.StatusRequestTimeout, "AI_CANCELED", "The AI request was canceled."), 0
	}
	if errors.Is(parentErr, context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return domain.ErrTimeout(), 0
	}
	var providerErr *domain.ProviderError
	if errors.As(err, &providerErr) {
		return providerErr.AppErr, providerErr.RetryAfter
	}
	var appErr *appErrors.AppError
	if errors.As(err, &appErr) {
		return appErr, 0
	}
	return domain.ErrProviderError(), 0
}

func errorCode(err error) string {
	var appErr *appErrors.AppError
	if errors.As(err, &appErr) {
		return appErr.Code
	}
	return "INTERNAL_ERROR"
}

func errorStatus(err error) int {
	var appErr *appErrors.AppError
	if errors.As(err, &appErr) {
		return appErr.HTTPStatus
	}
	return http.StatusInternalServerError
}

func (s *Service) logOutcome(requestID string, req domain.GenerateRequest, started time.Time, outcome string, status int, rateLimited, replay bool, workflow *generationWorkflow, compStats ...ComponentResolutionStats) {
	statusClass := fmt.Sprintf("%dxx", status/100)
	attrs := []any{
		"request_id", requestID,
		"mode", string(req.Mode),
		"elapsed_ms", time.Since(started).Milliseconds(),
		"outcome", outcome,
		"status_class", statusClass,
		"rate_limited", rateLimited,
		"replay", replay,
	}
	if workflow != nil {
		attrs = append(attrs, "provider", workflow.Provider, "model", workflow.Model, "prompt_version", workflow.promptVersion)
	}
	if len(compStats) > 0 && compStats[0].RequestedCount > 0 {
		attrs = append(attrs,
			"nib_components_requested", compStats[0].RequestedCount,
			"nib_components_resolved", compStats[0].Resolved,
			"nib_components_missed", compStats[0].Missed,
		)
	}
	s.logger.Info("ai_generate", attrs...)
}
