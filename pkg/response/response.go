package response

import (
	"encoding/json"
	"errors"
	"net/http"

	appErrors "github.com/drawbit/backend/pkg/errors"
)

// Response represents the standard unified API JSON response envelope.
type Response struct {
	Success bool            `json:"success"`
	Data    any             `json:"data,omitempty"`
	Error   *ErrorPayload   `json:"error,omitempty"`
}

type ErrorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

// JSON sends a JSON response with status code and data wrapped in the standard envelope.
func JSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)

	res := Response{
		Success: status >= 200 && status < 300,
		Data:    data,
	}

	_ = json.NewEncoder(w).Encode(res)
}

// OK sends a 200 OK response with data.
func OK(w http.ResponseWriter, data any) {
	JSON(w, http.StatusOK, data)
}

// Created sends a 201 Created response with data.
func Created(w http.ResponseWriter, data any) {
	JSON(w, http.StatusCreated, data)
}

// NoContent sends a 204 No Content response.
func NoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}

// Error translates any error into a proper HTTP status code and standard error response envelope.
func Error(w http.ResponseWriter, err error) {
	var appErr *appErrors.AppError
	if errors.As(err, &appErr) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(appErr.HTTPStatus)

		res := Response{
			Success: false,
			Error: &ErrorPayload{
				Code:    appErr.Code,
				Message: appErr.Message,
				Details: appErr.Details,
			},
		}

		_ = json.NewEncoder(w).Encode(res)
		return
	}

	// Default fallback to 500 Internal Server Error
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)

	res := Response{
		Success: false,
		Error: &ErrorPayload{
			Code:    appErrors.ErrCodeInternalServerError,
			Message: "An unexpected internal server error occurred",
		},
	}

	_ = json.NewEncoder(w).Encode(res)
}
