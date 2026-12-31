package interfaces

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"mime/multipart"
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
	service           *application.Service
	transcribeService *application.TranscribeService
}

type HandlerOption func(*Handler)

func WithTranscribeService(service *application.TranscribeService) HandlerOption {
	return func(h *Handler) {
		h.transcribeService = service
	}
}

func NewHandler(service *application.Service, opts ...HandlerOption) *Handler {
	h := &Handler{service: service}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

func (h *Handler) RegisterRoutes(r chi.Router, requireAuth func(http.Handler) http.Handler) {
	r.Route("/ai", func(r chi.Router) {
		r.Use(requireAuth)
		r.Get("/capabilities", h.capabilities)
		r.Post("/generate", h.generate)
		r.Post("/stream", h.stream)
		r.Post("/transcribe", h.transcribe)
	})
}

func (h *Handler) capabilities(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var interviewModes []string
	interviewEnabled := h.service.InterviewEnabled()
	if interviewEnabled {
		interviewModes = []string{"guided"}
	}
	response.OK(w, domain.CapabilitiesResponse{
		AIEnabled:          h.service.Enabled(),
		STTEnabled:         h.transcribeService.Enabled(),
		NibEnabled:         h.service.NibEnabled(),
		PlaygroundEnabled:  h.service.PlaygroundEnabled(),
		InterviewEnabled:   interviewEnabled,
		InterviewModes:     interviewModes,
		AIProvider:         h.service.ProviderName(),
		PlaygroundProvider: h.service.PlaygroundProviderName(),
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
		writeRetryAfter(w, outcome.RetryAfter)
		response.Error(w, err)
		return
	}

	response.OK(w, outcome.Response)
}

func (h *Handler) transcribe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.transcribeService.Enabled() {
		response.Error(w, domain.ErrSTTDisabled())
		return
	}

	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" {
		response.Error(w, domain.ErrSTTMediaType())
		return
	}

	maxAudioBytes := h.transcribeService.MaxAudioBytes()
	r.Body = http.MaxBytesReader(w, r.Body, int64(maxAudioBytes)+domain.MaxSTTMultipartOverhead)
	reader := multipart.NewReader(r.Body, params["boundary"])

	var audio []byte
	var language string
	seenAudio := false
	seenLanguage := false

	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				response.Error(w, domain.ErrAudioTooLarge())
				return
			}
			response.Error(w, domain.ErrInvalidRequest("Invalid multipart audio upload."))
			return
		}

		name := part.FormName()
		switch name {
		case "audio":
			if seenAudio {
				_ = part.Close()
				response.Error(w, domain.ErrInvalidRequest("Upload a single audio file per request."))
				return
			}
			seenAudio = true
			data, readErr := io.ReadAll(io.LimitReader(part, int64(maxAudioBytes)+1))
			_ = part.Close()
			if readErr != nil {
				var maxErr *http.MaxBytesError
				if errors.As(readErr, &maxErr) {
					response.Error(w, domain.ErrAudioTooLarge())
					return
				}
				response.Error(w, domain.ErrInvalidRequest("Could not read uploaded audio."))
				return
			}
			if len(data) > maxAudioBytes {
				response.Error(w, domain.ErrAudioTooLarge())
				return
			}
			audio = data
		case "language":
			if seenLanguage {
				_ = part.Close()
				response.Error(w, domain.ErrInvalidRequest("Duplicate language field."))
				return
			}
			seenLanguage = true
			rawLang, readErr := io.ReadAll(io.LimitReader(part, domain.MaxSTTLanguageBytes+1))
			_ = part.Close()
			if readErr != nil || len(rawLang) > domain.MaxSTTLanguageBytes {
				response.Error(w, domain.ErrInvalidRequest("Invalid language tag."))
				return
			}
			normalized, ok := domain.NormalizeLanguage(string(rawLang))
			if !ok {
				response.Error(w, domain.ErrInvalidRequest("Invalid language tag."))
				return
			}
			language = normalized
		default:
			_ = part.Close()
			response.Error(w, domain.ErrInvalidRequest("Unexpected form field in audio upload."))
			return
		}
	}

	if !seenAudio || len(audio) < domain.MinAudioBytes {
		response.Error(w, domain.ErrInvalidRequest("Audio recording is missing or too short."))
		return
	}

	format, ok := domain.SniffAudioFormat(audio)
	if !ok {
		response.Error(w, domain.ErrSTTMediaType())
		return
	}

	userID, _ := r.Context().Value(auth.ContextKeyUserID).(string)
	outcome, err := h.transcribeService.Transcribe(r.Context(), userID, domain.TranscribeRequest{
		Audio:    audio,
		Format:   format,
		Language: language,
	})
	if err != nil {
		writeRetryAfter(w, outcome.RetryAfter)
		response.Error(w, err)
		return
	}
	response.OK(w, outcome.Response)
}

func writeRetryAfter(w http.ResponseWriter, d time.Duration) {
	if d <= 0 {
		return
	}
	secs := int(math.Ceil(d.Seconds()))
	if secs < 1 {
		secs = 1
	}
	if secs > domain.MaxRetryAfterSeconds {
		secs = domain.MaxRetryAfterSeconds
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
}

func (h *Handler) runStream(w http.ResponseWriter, r *http.Request, userID string, req domain.GenerateRequest) {
	controller := http.NewResponseController(w)
	if req.DetailedNote || req.Mode == domain.ModeNib {
		_ = controller.SetWriteDeadline(time.Now().Add(55 * time.Second))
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
		switch update.Event {
		case "status":
			return send("status", map[string]string{"code": update.Status})
		case "meta":
			return send("meta", update.Meta)
		case "focus":
			return send("focus", update.Focus)
		case "explanation":
			return send("explanation", update.Explanation)
		case "clarification":
			return send("clarification", update.Clarification)
		case "preview":
			return send("preview", map[string]any{"op": update.Op})
		default:
			return send("update", update)
		}
	})
	if err != nil {
		if sequence == 0 {
			writeRetryAfter(w, outcome.RetryAfter)
			response.Error(w, err)
		} else {
			failure := response.ErrorPayload{Code: domain.CodeProviderError, Message: "AI couldn’t finish this request. Try again."}
			var appErr *appErrors.AppError
			if errors.As(err, &appErr) && isSafeStreamFailureCode(appErr.Code) {
				failure.Code = appErr.Code
				failure.Message = appErr.Message
				failure.Details = appErr.Details
			}
			_ = send("failed", failure)
		}
		return
	}
	_ = send("completed", outcome.Response)
}

func isSafeStreamFailureCode(code string) bool {
	switch code {
	case domain.CodeProviderInvalid,
		domain.CodeTimeout,
		domain.CodeProviderQuota,
		domain.CodeCreditsExhausted,
		domain.CodePlusRequired,
		domain.CodeRateLimited,
		domain.CodeConcurrencyLimited:
		return true
	default:
		return false
	}
}
