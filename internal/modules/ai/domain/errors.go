package domain

import (
	"net/http"
	"time"

	appErrors "github.com/drawbit/backend/pkg/errors"
)

const (
	CodeDisabled             = "AI_DISABLED"
	CodeInvalidRequest       = "AI_INVALID_REQUEST"
	CodePayloadTooLarge      = "AI_PAYLOAD_TOO_LARGE"
	CodeUnsupportedMediaType = "AI_UNSUPPORTED_MEDIA_TYPE"
	CodePlusRequired         = "AI_PLUS_REQUIRED"
	CodeCreditsExhausted     = "AI_CREDITS_EXHAUSTED"
	CodeRequestInProgress    = "AI_REQUEST_IN_PROGRESS"
	CodeRequestConflict      = "AI_REQUEST_CONFLICT"
	CodeRequestExpiredReplay = "AI_REQUEST_EXPIRED_REPLAY"
	CodeRateLimited          = "AI_RATE_LIMITED"
	CodeConcurrencyLimited   = "AI_CONCURRENCY_LIMITED"
	CodeLimiterUnavailable   = "AI_LIMITER_UNAVAILABLE"
	CodeProviderError        = "AI_PROVIDER_ERROR"
	CodeProviderInvalid      = "AI_PROVIDER_INVALID_OUTPUT"
	CodeProviderQuota        = "AI_PROVIDER_QUOTA"
	CodeTimeout              = "AI_TIMEOUT"
	CodeSTTDisabled          = "STT_DISABLED"
)

func NewError(status int, code, message string) *appErrors.AppError {
	return &appErrors.AppError{
		Code:       code,
		Message:    message,
		HTTPStatus: status,
	}
}

func ErrDisabled() *appErrors.AppError {
	return NewError(http.StatusServiceUnavailable, CodeDisabled, "AI generation is currently disabled.")
}

func ErrInvalidRequest(message string) *appErrors.AppError {
	return NewError(http.StatusBadRequest, CodeInvalidRequest, message)
}

func ErrPayloadTooLarge() *appErrors.AppError {
	return NewError(http.StatusRequestEntityTooLarge, CodePayloadTooLarge, "Request body exceeds the 64 KiB limit.")
}

func ErrUnsupportedMediaType() *appErrors.AppError {
	return NewError(http.StatusUnsupportedMediaType, CodeUnsupportedMediaType, "Content-Type must be application/json.")
}

func ErrPlusRequired() *appErrors.AppError {
	return NewError(http.StatusForbidden, CodePlusRequired, "An active Plus subscription is required to use AI.")
}

func ErrCreditsExhausted(limit int, resetAt time.Time) *appErrors.AppError {
	details := map[string]any{
		"creditsRemaining": 0,
		"creditsLimit":     limit,
	}
	if !resetAt.IsZero() {
		details["creditsResetAt"] = resetAt.UTC().Format(time.RFC3339)
	}
	return &appErrors.AppError{
		Code:       CodeCreditsExhausted,
		Message:    "No AI credits remaining for this billing period.",
		HTTPStatus: http.StatusPaymentRequired,
		Details:    details,
	}
}

func ErrRequestInProgress() *appErrors.AppError {
	return NewError(http.StatusConflict, CodeRequestInProgress, "This AI request is already in progress.")
}

func ErrRequestConflict() *appErrors.AppError {
	return NewError(http.StatusConflict, CodeRequestConflict, "This requestId was already used with different input.")
}

func ErrRequestExpiredReplay() *appErrors.AppError {
	return NewError(http.StatusConflict, CodeRequestExpiredReplay, "This request already completed, and its cached result has expired.")
}

func ErrRateLimited(code, message string) *appErrors.AppError {
	return NewError(http.StatusTooManyRequests, code, message)
}

func ErrLimiterUnavailable() *appErrors.AppError {
	return NewError(http.StatusServiceUnavailable, CodeLimiterUnavailable, "AI admission control is temporarily unavailable.")
}

func ErrProviderError() *appErrors.AppError {
	return NewError(http.StatusBadGateway, CodeProviderError, "The AI provider could not complete this request.")
}

func ErrProviderInvalidOutput(message string) *appErrors.AppError {
	return NewError(http.StatusBadGateway, CodeProviderInvalid, message)
}

func ErrTimeout() *appErrors.AppError {
	return NewError(http.StatusGatewayTimeout, CodeTimeout, "The AI request timed out before finishing.")
}

func ErrSTTDisabled() *appErrors.AppError {
	return NewError(http.StatusServiceUnavailable, CodeSTTDisabled, "Voice input is currently disabled.")
}

func ErrAudioTooLarge() *appErrors.AppError {
	return NewError(http.StatusRequestEntityTooLarge, CodePayloadTooLarge, "Audio recording exceeds the maximum allowed size.")
}

func ErrSTTMediaType() *appErrors.AppError {
	return NewError(http.StatusUnsupportedMediaType, CodeUnsupportedMediaType, "Unsupported audio format.")
}

// ProviderError carries a safe Drawbit status/code plus optional bounded retry hint.
type ProviderError struct {
	AppErr     error
	RetryAfter time.Duration
	StatusCode int
	Reason     string
}

func (e *ProviderError) Error() string { return e.AppErr.Error() }
func (e *ProviderError) Unwrap() error { return e.AppErr }

// AdmissionOutcome represents the decision returned by the request store.
type AdmissionOutcome int

const (
	AdmissionGranted AdmissionOutcome = iota
	AdmissionReplay
)

type AdmissionResult struct {
	Outcome        AdmissionOutcome
	AdmissionMonth string
	Credits        CreditState
	ReplayResponse *GenerateResponse
}
