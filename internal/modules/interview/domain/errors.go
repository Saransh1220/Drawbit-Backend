package domain

import (
	"net/http"

	appErrors "github.com/drawbit/backend/pkg/errors"
)

const (
	CodeDisabled          = "INTERVIEW_DISABLED"
	CodeNotFound          = "INTERVIEW_NOT_FOUND"
	CodeInvalidRequest    = "INTERVIEW_INVALID_REQUEST"
	CodeInvalidTransition = "INTERVIEW_INVALID_TRANSITION"
	CodeBoardConflict     = "INTERVIEW_BOARD_CONFLICT"
	CodeRevisionConflict  = "INTERVIEW_REVISION_CONFLICT"
	CodeRequestConflict   = "INTERVIEW_REQUEST_CONFLICT"
	CodeRequestInProgress = "INTERVIEW_REQUEST_IN_PROGRESS"
	CodeActiveLimit       = "INTERVIEW_ACTIVE_LIMIT"
	CodePayloadTooLarge   = "INTERVIEW_PAYLOAD_TOO_LARGE"
	CodeValidation        = "INTERVIEW_VALIDATION"
	CodeUnsupportedMedia  = "INTERVIEW_UNSUPPORTED_MEDIA_TYPE"
	CodeAccountRequired   = "INTERVIEW_ACCOUNT_REQUIRED"
	CodeRateLimited       = "INTERVIEW_RATE_LIMITED"
	CodeStageCapReached   = "INTERVIEW_STAGE_CAP_REACHED"
)

func ErrDisabled() *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodeDisabled,
		Message:    "Nib Interview Room is currently disabled for new sessions and AI turns.",
		HTTPStatus: http.StatusServiceUnavailable,
	}
}

func ErrNotFound() *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodeNotFound,
		Message:    "Interview resource not found.",
		HTTPStatus: http.StatusNotFound,
	}
}

func ErrInvalidRequest(msg string) *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodeInvalidRequest,
		Message:    msg,
		HTTPStatus: http.StatusBadRequest,
	}
}

func ErrInvalidTransition(msg string) *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodeInvalidTransition,
		Message:    msg,
		HTTPStatus: http.StatusConflict,
	}
}

func ErrBoardConflict(latestRevision int64) *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodeBoardConflict,
		Message:    "This board was updated in another tab or session. Reload to sync or keep a local copy.",
		HTTPStatus: http.StatusConflict,
		Details:    map[string]any{"boardRevision": latestRevision},
	}
}

func ErrRevisionConflict(latestRevision int64) *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodeRevisionConflict,
		Message:    "This interview updated elsewhere. Refresh to load the latest state.",
		HTTPStatus: http.StatusConflict,
		Details:    map[string]any{"attemptRevision": latestRevision},
	}
}

func ErrRequestConflict() *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodeRequestConflict,
		Message:    "This requestId was already used with different input.",
		HTTPStatus: http.StatusConflict,
	}
}

func ErrRequestInProgress() *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodeRequestInProgress,
		Message:    "Another interview turn is already running for this attempt.",
		HTTPStatus: http.StatusConflict,
	}
}

func ErrActiveLimit() *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodeActiveLimit,
		Message:    "You already have 3 active interview attempts. Finish or delete one before starting another.",
		HTTPStatus: http.StatusConflict,
		Details:    map[string]any{"maxActiveAttempts": MaxActiveAttemptsPerAccount},
	}
}

func ErrPayloadTooLarge(msg string) *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodePayloadTooLarge,
		Message:    msg,
		HTTPStatus: http.StatusRequestEntityTooLarge,
	}
}

func ErrValidation(msg string) *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodeValidation,
		Message:    msg,
		HTTPStatus: http.StatusUnprocessableEntity,
	}
}

func ErrUnsupportedMediaType() *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodeUnsupportedMedia,
		Message:    "Content-Type must be application/json.",
		HTTPStatus: http.StatusUnsupportedMediaType,
	}
}

func ErrStageCapReached(msg string) *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodeStageCapReached,
		Message:    msg,
		HTTPStatus: http.StatusUnprocessableEntity,
	}
}

func ErrAccountRequired() *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodeAccountRequired,
		Message:    "Sign in with a full account to save progress and start interview sessions.",
		HTTPStatus: http.StatusForbidden,
	}
}

func ErrRateLimited(msg string) *appErrors.AppError {
	return &appErrors.AppError{
		Code:       CodeRateLimited,
		Message:    msg,
		HTTPStatus: http.StatusTooManyRequests,
	}
}
