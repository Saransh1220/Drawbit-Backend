package interfaces

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	auth "github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/drawbit/backend/internal/modules/interview/application"
	"github.com/drawbit/backend/internal/modules/interview/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
)

const maxJSONBodySmall = 32 << 10 // 32 KiB for lifecycle/turn commands

type Handler struct {
	service *application.Service
	limiter *perAccountLimiter
}

func NewHandler(service *application.Service) *Handler {
	return &Handler{
		service: service,
		limiter: newPerAccountLimiter(),
	}
}

func (h *Handler) RegisterRoutes(r chi.Router, requireAuth func(http.Handler) http.Handler) {
	r.Route("/interview", func(r chi.Router) {
		r.Use(requireAuth)
		r.Get("/catalog", h.getCatalog)
		r.Get("/progress", h.getProgress)
		r.Get("/questions", h.listQuestions)
		r.Get("/questions/{slug}", h.getQuestion)
		r.Put("/questions/{slug}/bookmark", h.setBookmark)
		r.Post("/attempts", h.createAttempt)
		r.Get("/attempts", h.listAttempts)
		r.Get("/attempts/{id}", h.getAttempt)
		r.Put("/attempts/{id}/board", h.saveBoard)
		r.Post("/attempts/{id}/turns/stream", h.streamTurn)
		r.Get("/attempts/{id}/turns/{requestId}", h.getTurn)
		r.Post("/attempts/{id}/actions", h.applyAction)
		r.Get("/attempts/{id}/report", h.getReport)
		r.Delete("/attempts/{id}", h.deleteAttempt)
	})
}

func (h *Handler) checkLimit(w http.ResponseWriter, r *http.Request, group string, limit int, window time.Duration) bool {
	if h.limiter == nil {
		return true
	}
	ok, retryAfter := h.limiter.allow(userIDFrom(r), group, limit, window)
	if !ok {
		secs := int(retryAfter.Seconds())
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		response.Error(w, domain.ErrRateLimited("Too many interview requests. Please wait a moment and try again."))
		return false
	}
	return true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		response.Error(w, domain.ErrUnsupportedMediaType())
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			response.Error(w, domain.ErrPayloadTooLarge("Request body exceeds the allowed size limit."))
			return false
		}
		response.Error(w, domain.ErrInvalidRequest("Request body must be a valid JSON object with allowed fields only."))
		return false
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		response.Error(w, domain.ErrInvalidRequest("Request body must contain a single JSON object."))
		return false
	}
	return true
}

func userIDFrom(r *http.Request) string {
	id, _ := r.Context().Value(auth.ContextKeyUserID).(string)
	return id
}

func (h *Handler) getCatalog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.checkLimit(w, r, "catalog_read", 120, time.Minute) {
		return
	}
	cat, err := h.service.GetCatalog(r.Context(), userIDFrom(r))
	if err != nil {
		response.Error(w, err)
		return
	}
	response.OK(w, cat)
}

func (h *Handler) getProgress(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.checkLimit(w, r, "catalog_read", 120, time.Minute) {
		return
	}
	prog, err := h.service.GetProgress(r.Context(), userIDFrom(r))
	if err != nil {
		response.Error(w, err)
		return
	}
	response.OK(w, prog)
}

func (h *Handler) listQuestions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.checkLimit(w, r, "catalog_read", 120, time.Minute) {
		return
	}
	q := r.URL.Query()
	search := strings.TrimSpace(q.Get("search"))
	if utf8.RuneCountInString(search) > 100 {
		response.Error(w, domain.ErrInvalidRequest("search query must be 100 characters or fewer."))
		return
	}
	diff := domain.Difficulty(strings.TrimSpace(q.Get("difficulty")))
	switch diff {
	case "", domain.DifficultyFoundations, domain.DifficultyIntermediate, domain.DifficultyAdvanced:
	default:
		response.Error(w, domain.ErrInvalidRequest("Invalid difficulty filter."))
		return
	}
	topic := domain.Topic(strings.TrimSpace(q.Get("topic")))
	switch topic {
	case "", domain.TopicFundamentals, domain.TopicAsync, domain.TopicStorage, domain.TopicRealtime, domain.TopicReliability:
	default:
		response.Error(w, domain.ErrInvalidRequest("Invalid topic filter."))
		return
	}
	status := strings.TrimSpace(q.Get("status"))
	switch status {
	case "", "not_started", "in_progress", "completed", "bookmarked":
	default:
		response.Error(w, domain.ErrInvalidRequest("Invalid status filter."))
		return
	}
	sortBy := strings.TrimSpace(q.Get("sort"))
	switch sortBy {
	case "", "recommended", "difficulty", "duration", "recent":
	default:
		response.Error(w, domain.ErrInvalidRequest("Invalid sort option."))
		return
	}
	maxMinutes := 0
	if raw := strings.TrimSpace(q.Get("maxMinutes")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 10 || n > 240 {
			response.Error(w, domain.ErrInvalidRequest("maxMinutes must be between 10 and 240."))
			return
		}
		maxMinutes = n
	}
	limit := 20
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 50 {
			response.Error(w, domain.ErrInvalidRequest("limit must be between 1 and 50."))
			return
		}
		limit = n
	}
	res, err := h.service.ListQuestions(r.Context(), userIDFrom(r), application.CatalogQuery{
		Search:     search,
		Difficulty: diff,
		Topic:      topic,
		Status:     status,
		Sort:       sortBy,
		MaxMinutes: maxMinutes,
		Limit:      limit,
		Cursor:     strings.TrimSpace(q.Get("cursor")),
	})
	if err != nil {
		response.Error(w, err)
		return
	}
	response.OK(w, map[string]any{
		"questions":        res.Questions,
		"upcoming":         res.Upcoming,
		"page":             res.Page,
		"interviewEnabled": h.service.Enabled(),
	})
}

func (h *Handler) getQuestion(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.checkLimit(w, r, "catalog_read", 120, time.Minute) {
		return
	}
	version := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("version")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			response.Error(w, domain.ErrInvalidRequest("version must be a positive integer."))
			return
		}
		version = n
	}
	q, err := h.service.GetQuestion(r.Context(), userIDFrom(r), chi.URLParam(r, "slug"), version)
	if err != nil {
		response.Error(w, err)
		return
	}
	response.OK(w, q)
}

func (h *Handler) setBookmark(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.checkLimit(w, r, "bookmark", 30, time.Minute) {
		return
	}
	var body struct {
		Bookmarked bool `json:"bookmarked"`
	}
	if !decodeJSON(w, r, maxJSONBodySmall, &body) {
		return
	}
	prog, err := h.service.SetBookmark(r.Context(), userIDFrom(r), chi.URLParam(r, "slug"), body.Bookmarked)
	if err != nil {
		response.Error(w, err)
		return
	}
	response.OK(w, map[string]any{
		"questionSlug": chi.URLParam(r, "slug"),
		"progress":     prog,
	})
}

func (h *Handler) createAttempt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.checkLimit(w, r, "attempts_create", 10, time.Minute) {
		return
	}
	var body struct {
		QuestionSlug   string                `json:"questionSlug"`
		ClientStartID  string                `json:"clientStartId"`
		Mode           domain.Mode           `json:"mode"`
		CandidateLevel domain.CandidateLevel `json:"candidateLevel"`
	}
	if !decodeJSON(w, r, maxJSONBodySmall, &body) {
		return
	}
	room, err := h.service.CreateAttempt(r.Context(), userIDFrom(r), body.QuestionSlug, body.ClientStartID, body.Mode, body.CandidateLevel)
	if err != nil {
		response.Error(w, err)
		return
	}
	response.Created(w, room)
}

func (h *Handler) listAttempts(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	limit := 20
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 50 {
			response.Error(w, domain.ErrInvalidRequest("limit must be between 1 and 50."))
			return
		}
		limit = n
	}
	items, err := h.service.ListAttempts(r.Context(), userIDFrom(r), limit)
	if err != nil {
		response.Error(w, err)
		return
	}
	response.OK(w, map[string]any{"attempts": items})
}

func (h *Handler) getAttempt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	room, err := h.service.GetRoomState(r.Context(), userIDFrom(r), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, err)
		return
	}
	response.OK(w, room)
}

func (h *Handler) saveBoard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.checkLimit(w, r, "board_save", 30, time.Minute) {
		return
	}
	var body struct {
		BaseBoardRevision int64           `json:"baseBoardRevision"`
		Scene             json.RawMessage `json:"scene"`
	}
	if !decodeJSON(w, r, domain.MaxBoardBytes+4096, &body) {
		return
	}
	board, attemptRev, err := h.service.SaveBoard(r.Context(), userIDFrom(r), chi.URLParam(r, "id"), body.BaseBoardRevision, body.Scene)
	if err != nil {
		response.Error(w, err)
		return
	}
	response.OK(w, map[string]any{
		"boardRevision":   board.BoardRevision,
		"attemptRevision": attemptRev,
		"elementCount":    board.ElementCount,
		"updatedAt":       board.UpdatedAt,
	})
}

func (h *Handler) applyAction(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.checkLimit(w, r, "actions", 60, time.Minute) {
		return
	}
	var body domain.ActionRequest
	if !decodeJSON(w, r, maxJSONBodySmall, &body) {
		return
	}
	attempt, cp, err := h.service.ApplyAction(r.Context(), userIDFrom(r), chi.URLParam(r, "id"), body)
	if err != nil {
		response.Error(w, err)
		return
	}
	response.OK(w, map[string]any{
		"attempt":    attempt,
		"checkpoint": cp,
		"serverNow":  time.Now().UTC(),
	})
}

func (h *Handler) getTurn(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	turn, attempt, report, err := h.service.GetTurnByRequestID(r.Context(), userIDFrom(r), chi.URLParam(r, "id"), chi.URLParam(r, "requestId"))
	if err != nil {
		response.Error(w, err)
		return
	}
	response.OK(w, map[string]any{
		"turn":    turn,
		"attempt": attempt,
		"report":  report,
	})
}

func (h *Handler) getReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	attempt, report, err := h.service.GetReport(r.Context(), userIDFrom(r), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, err)
		return
	}
	response.OK(w, map[string]any{
		"reportStatus": attempt.ReportStatus,
		"status":       attempt.Status,
		"report":       report,
	})
}

func (h *Handler) deleteAttempt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if err := h.service.DeleteAttempt(r.Context(), userIDFrom(r), chi.URLParam(r, "id")); err != nil {
		response.Error(w, err)
		return
	}
	response.NoContent(w)
}

func (h *Handler) streamTurn(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.checkLimit(w, r, "turns_stream", 30, time.Minute) {
		return
	}
	var req domain.TurnRequest
	if !decodeJSON(w, r, maxJSONBodySmall, &req) {
		return
	}
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(65 * time.Second))
	startedSSE := false
	lastSeq := 0
	err := h.service.RunTurnStream(r.Context(), userIDFrom(r), chi.URLParam(r, "id"), req, func(ev domain.StreamEvent) error {
		data, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		if !startedSSE {
			startedSSE = true
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.Header().Set("X-Accel-Buffering", "no")
		}
		if ev.Sequence > lastSeq {
			lastSeq = ev.Sequence
		}
		if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Sequence, ev.Event, data); err != nil {
			return err
		}
		return controller.Flush()
	})
	if err != nil {
		if !startedSSE {
			response.Error(w, err)
			return
		}
		code := "INTERVIEW_STREAM_FAILED"
		var appErr *appErrors.AppError
		if errors.As(err, &appErr) && appErr.Code != "" {
			code = appErr.Code
		}
		failSeq := lastSeq + 1
		failPayload, _ := json.Marshal(map[string]any{
			"requestId": req.RequestID,
			"sequence":  failSeq,
			"code":      code,
			"message":   "Nib couldn't finish this turn. Your board is safe—try again.",
		})
		_, _ = fmt.Fprintf(w, "id: %d\nevent: turn.failed\ndata: %s\n\n", failSeq, failPayload)
		_ = controller.Flush()
	}
}
