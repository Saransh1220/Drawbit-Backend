package application

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/shared/config"
	appErrors "github.com/drawbit/backend/pkg/errors"
)

// Transcriber abstracts the outbound speech-to-text provider (Groq in production, fake in tests).
type Transcriber interface {
	Transcribe(ctx context.Context, req domain.TranscribeRequest) (domain.TranscribeResponse, error)
}

// EntitlementChecker performs a read-only check that the user has active Plus access.
type EntitlementChecker interface {
	HasActivePlus(ctx context.Context, userID string) (bool, error)
}

// TranscribeLimiter owns distributed rate and concurrency limits for STT requests.
type TranscribeLimiter interface {
	Acquire(ctx context.Context, userID string) (release func(), retryAfter time.Duration, err error)
}

type TranscribeOutcome struct {
	Response   domain.TranscribeResponse
	RetryAfter time.Duration
}

type TranscribeService struct {
	cfg         config.STTConfig
	transcriber Transcriber
	entitlement EntitlementChecker
	limiter     TranscribeLimiter
	logger      *slog.Logger
	now         func() time.Time
}

type TranscribeOption func(*TranscribeService)

func WithTranscribeLogger(logger *slog.Logger) TranscribeOption {
	return func(s *TranscribeService) {
		if logger != nil {
			s.logger = logger
		}
	}
}

func WithTranscribeClock(clock func() time.Time) TranscribeOption {
	return func(s *TranscribeService) {
		if clock != nil {
			s.now = clock
		}
	}
}

func NewTranscribeService(
	cfg config.STTConfig,
	transcriber Transcriber,
	entitlement EntitlementChecker,
	limiter TranscribeLimiter,
	opts ...TranscribeOption,
) *TranscribeService {
	s := &TranscribeService{
		cfg:         cfg,
		transcriber: transcriber,
		entitlement: entitlement,
		limiter:     limiter,
		logger:      slog.Default(),
		now:         func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *TranscribeService) Enabled() bool {
	return s != nil && s.cfg.Enabled && s.transcriber != nil && s.entitlement != nil && s.limiter != nil
}

func (s *TranscribeService) MaxAudioBytes() int {
	if s.cfg.MaxAudioBytes > 0 {
		return s.cfg.MaxAudioBytes
	}
	return 5 << 20
}

func (s *TranscribeService) Transcribe(ctx context.Context, userID string, req domain.TranscribeRequest) (TranscribeOutcome, error) {
	started := s.now()
	if !s.Enabled() {
		return TranscribeOutcome{}, domain.ErrSTTDisabled()
	}
	if userID == "" {
		return TranscribeOutcome{}, appErrors.NewUnauthorized("Authentication is required.")
	}
	if len(req.Audio) < domain.MinAudioBytes {
		return TranscribeOutcome{}, domain.ErrInvalidRequest("Audio recording is too short.")
	}
	if len(req.Audio) > s.MaxAudioBytes() {
		return TranscribeOutcome{}, domain.ErrAudioTooLarge()
	}
	if req.Format.Extension == "" || req.Format.MimeType == "" {
		return TranscribeOutcome{}, domain.ErrSTTMediaType()
	}

	deadline := s.cfg.RequestDeadline
	if deadline <= 0 {
		deadline = 15 * time.Second
	}
	providerTimeout := s.cfg.ProviderTimeout
	if providerTimeout <= 0 || providerTimeout >= deadline {
		providerTimeout = 12 * time.Second
	}

	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	// 1. Check entitlement BEFORE consuming Redis quota or calling Groq.
	eligible, err := s.entitlement.HasActivePlus(ctx, userID)
	if err != nil {
		s.logOutcome(started, req.Format.Name, len(req.Audio), "entitlement_error", http.StatusInternalServerError)
		return TranscribeOutcome{}, err
	}
	if !eligible {
		s.logOutcome(started, req.Format.Name, len(req.Audio), "plus_required", http.StatusForbidden)
		return TranscribeOutcome{}, domain.ErrPlusRequired()
	}

	// 2. Acquire per-user and global distributed STT slots (fail-closed).
	release, retryAfter, err := s.limiter.Acquire(ctx, userID)
	if err != nil {
		s.logOutcome(started, req.Format.Name, len(req.Audio), "rate_limited", statusFromError(err))
		return TranscribeOutcome{RetryAfter: retryAfter}, err
	}
	defer release()

	// 3. Call Groq with shorter provider budget.
	providerCtx, providerCancel := context.WithTimeout(ctx, providerTimeout)
	defer providerCancel()

	resp, err := s.transcriber.Transcribe(providerCtx, req)
	if err != nil {
		var pErr *domain.ProviderError
		if errors.As(err, &pErr) {
			s.logOutcome(started, req.Format.Name, len(req.Audio), "provider_error", pErr.StatusCode)
			return TranscribeOutcome{RetryAfter: pErr.RetryAfter}, pErr.AppErr
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			s.logOutcome(started, req.Format.Name, len(req.Audio), "timeout", http.StatusGatewayTimeout)
			return TranscribeOutcome{}, domain.ErrTimeout()
		}
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			s.logOutcome(started, req.Format.Name, len(req.Audio), "canceled", 499)
			return TranscribeOutcome{}, context.Canceled
		}
		s.logOutcome(started, req.Format.Name, len(req.Audio), "provider_error", http.StatusBadGateway)
		return TranscribeOutcome{}, err
	}

	s.logOutcome(started, req.Format.Name, len(req.Audio), "completed", http.StatusOK)
	return TranscribeOutcome{Response: resp}, nil
}

func (s *TranscribeService) logOutcome(started time.Time, format string, bytes int, outcome string, status int) {
	// Never log audio bytes, transcripts, filenames, or Authorization headers.
	s.logger.Info("ai_stt_request",
		"format", format,
		"audioBytes", bytes,
		"elapsedMs", s.now().Sub(started).Milliseconds(),
		"status", status,
		"outcome", outcome,
	)
}

func statusFromError(err error) int {
	var appErr *appErrors.AppError
	if errors.As(err, &appErr) && appErr.HTTPStatus > 0 {
		return appErr.HTTPStatus
	}
	return http.StatusInternalServerError
}
