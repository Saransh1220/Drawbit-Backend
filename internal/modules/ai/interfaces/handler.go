package interfaces

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/application"
	"github.com/drawbit/backend/internal/modules/ai/domain"
	auth "github.com/drawbit/backend/internal/modules/auth/interfaces"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
)

type Handler struct {
	service *application.Service
}

func NewHandler(service *application.Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) RegisterRoutes(r chi.Router, requireAuth func(http.Handler) http.Handler) {
	r.Route("/ai", func(r chi.Router) {
		r.Use(requireAuth)
		r.Post("/generate", h.generate)
		r.Post("/stream", h.stream)
	})
}

func (h *Handler) generate(w http.ResponseWriter, r *http.Request) {
	h.run(w, r, false)
}

func (h *Handler) stream(w http.ResponseWriter, r *http.Request) {
	h.run(w, r, true)
}

func (h *Handler) run(w http.ResponseWriter, r *http.Request, stream bool) {
	w.Header().Set("Cache-Control", "no-store")

	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		response.Error(w, domain.ErrUnsupportedMediaType())
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, domain.MaxRequestBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	var req domain.GenerateRequest
	if err := decoder.Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			response.Error(w, domain.ErrPayloadTooLarge())
			return
		}
		response.Error(w, domain.ErrInvalidRequest("Request body must be a valid JSON object with allowed fields only."))
		return
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		response.Error(w, domain.ErrInvalidRequest("Request body must contain a single JSON object."))
		return
	}

	userID, _ := r.Context().Value(auth.ContextKeyUserID).(string)
	if stream {
		h.runStream(w, r, userID, req)
		return
	}
	outcome, err := h.service.Generate(r.Context(), userID, req)
	if err != nil {
		if outcome.RetryAfter > 0 {
			secs := int(math.Ceil(outcome.RetryAfter.Seconds()))
			if secs < 1 {
				secs = 1
			}
			if secs > domain.MaxRetryAfterSeconds {
				secs = domain.MaxRetryAfterSeconds
			}
			w.Header().Set("Retry-After", strconv.Itoa(secs))
		}
		response.Error(w, err)
		return
	}

	response.OK(w, outcome.Response)
}

func (h *Handler) runStream(w http.ResponseWriter, r *http.Request, userID string, req domain.GenerateRequest) {
	controller := http.NewResponseController(w)
	if req.DetailedNote {
		_ = controller.SetWriteDeadline(time.Now().Add(50 * time.Second))
	}
	sequence := 0
	send := func(kind string, value any) error {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if sequence == 0 {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.Header().Set("X-Accel-Buffering", "no")
		}
		sequence++
		if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", sequence, kind, data); err != nil {
			return err
		}
		return controller.Flush()
	}
	outcome, err := h.service.Stream(r.Context(), userID, req, func(update application.StreamUpdate) error {
		return send("update", update)
	})
	if err != nil {
		if sequence == 0 {
			if outcome.RetryAfter > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(outcome.RetryAfter.Seconds()))))
			}
			response.Error(w, err)
		} else {
			failure := response.ErrorPayload{Code: domain.CodeProviderError, Message: "AI couldn’t finish this request. Try again."}
			var appErr *appErrors.AppError
			if errors.As(err, &appErr) && (appErr.Code == domain.CodeProviderInvalid || appErr.Code == domain.CodeTimeout) {
				failure.Code = appErr.Code
				failure.Message = appErr.Message
			}
			_ = send("failed", failure)
		}
		return
	}
	_ = send("completed", outcome.Response)
}
