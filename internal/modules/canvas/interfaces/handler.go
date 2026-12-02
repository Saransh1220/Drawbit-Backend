package interfaces

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	authHTTP "github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
	chiMiddleware "github.com/go-chi/chi/v5/middleware"
)

type Handler struct {
	service *application.Service
	logger  *slog.Logger
}

func NewHandler(service *application.Service, logger *slog.Logger) *Handler {
	return &Handler{service: service, logger: logger}
}

func (h *Handler) RegisterRoutes(r chi.Router, auth, plus func(http.Handler) http.Handler) {
	r.Route("/canvases", func(r chi.Router) {
		r.Use(h.private)
		r.Use(auth)
		r.With(plus).Get("/", h.list)
		r.With(plus).Get("/{id}", h.open)
		r.Post("/", h.create)
		r.Put("/{id}", h.save)
	})
}

func (h *Handler) private(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if h.service == nil {
			response.Error(w, &appErrors.AppError{
				Code: "CLOUD_CANVAS_UNAVAILABLE", Message: "Cloud canvases are currently unavailable", HTTPStatus: http.StatusServiceUnavailable,
			})
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")) == "" {
			response.Error(w, appErrors.NewUnauthorized("missing or invalid authorization header"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func owner(r *http.Request) string {
	id, _ := r.Context().Value(authHTTP.ContextKeyUserID).(string)
	return id
}

func (h *Handler) failure(w http.ResponseWriter, r *http.Request, operation string, err error) {
	var public *appErrors.AppError
	if !errors.As(err, &public) {
		category := "storage_or_encryption"
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			category = "request_ended"
		}
		h.logger.Warn("canvas operation failed", "request_id", chiMiddleware.GetReqID(r.Context()), "operation", operation, "category", category)
	}
	response.Error(w, err)
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var body createBody
	if err := decodeBody(w, r, &body); err != nil {
		response.Error(w, err)
		return
	}
	meta, err := h.service.Create(r.Context(), owner(r), application.CreateCommand{
		CanvasID: body.ID, Title: body.Title, WorkspaceID: body.WorkspaceID, FolderID: body.FolderID,
		Mutation: application.Mutation{ID: body.MutationID, ClientID: body.ClientID, Payload: body.Payload},
	})
	h.writeMutation(w, r, "create", http.StatusCreated, meta, err)
}

func (h *Handler) save(w http.ResponseWriter, r *http.Request) {
	var body saveBody
	if err := decodeBody(w, r, &body); err != nil {
		response.Error(w, err)
		return
	}
	meta, err := h.service.Save(r.Context(), owner(r), application.SaveCommand{
		CanvasID: chi.URLParam(r, "id"), ExpectedRevision: body.ExpectedRevision,
		Mutation: application.Mutation{ID: body.MutationID, ClientID: body.ClientID, Payload: body.Payload},
	})
	h.writeMutation(w, r, "save", http.StatusOK, meta, err)
}

func (h *Handler) writeMutation(w http.ResponseWriter, r *http.Request, operation string, status int, meta domain.Metadata, err error) {
	if err != nil {
		h.failure(w, r, operation, err)
		return
	}
	response.JSON(w, status, map[string]any{"canvas": toCanvas(meta)})
}

func (h *Handler) open(w http.ResponseWriter, r *http.Request) {
	meta, payload, err := h.service.Open(r.Context(), owner(r), chi.URLParam(r, "id"))
	if err != nil {
		h.failure(w, r, "open", err)
		return
	}
	response.OK(w, map[string]any{"canvas": toCanvas(meta), "payload": payload})
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	query, cursor, err := parsePage(r, owner(r), time.Now().UTC())
	if err != nil {
		response.Error(w, err)
		return
	}
	items, err := h.service.List(r.Context(), owner(r), query)
	if err != nil {
		h.failure(w, r, "list", err)
		return
	}
	var next *string
	if len(items) > query.Limit {
		items = items[:query.Limit]
		last := items[len(items)-1]
		cursor.Time, cursor.ID = last.UpdatedAt.UTC(), last.ID
		raw, _ := json.Marshal(cursor)
		encoded := base64.RawURLEncoding.EncodeToString(raw)
		next = &encoded
	}
	out := make([]canvasDTO, len(items))
	for i, item := range items {
		out[i] = toCanvas(item)
	}
	response.OK(w, map[string]any{"items": out, "nextCursor": next})
}
