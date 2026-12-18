package interfaces

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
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
		r.Get("/workspaces/{workspace}", h.teamList)
		r.Get("/workspaces/{workspace}/{id}", h.teamOpen)
		r.Post("/workspaces/{workspace}", h.teamCreate)
		r.Put("/workspaces/{workspace}/{id}", h.teamSave)
		r.Put("/workspaces/{workspace}/{id}/assets/{fileId}", h.uploadTeamAsset)
		r.Get("/workspaces/{workspace}/{id}/assets/{fileId}", h.getTeamAsset)
		r.Delete("/workspaces/{workspace}/{id}", h.delete)
		r.Patch("/workspaces/{workspace}/{id}/rename", h.rename)
		r.Patch("/workspaces/{workspace}/{id}/access", h.teamMove)
		r.Get("/workspaces/{workspace}/{id}/viewers", h.privateViewers)
		r.Put("/workspaces/{workspace}/{id}/viewers/{member}", h.grantPrivateViewer)
		r.Delete("/workspaces/{workspace}/{id}/viewers/{member}", h.revokePrivateViewer)
		r.With(plus).Get("/workspaces/{workspace}/trash", h.teamTrash)
		r.With(plus).Get("/workspaces/{workspace}/{id}/versions", h.history)
		r.With(plus).Get("/workspaces/{workspace}/{id}/versions/{versionId}", h.previewVersion)
		r.With(plus).Get("/workspaces/{workspace}/{id}/versions/{versionId}/assets/{fileId}", h.getTeamAsset)
		r.Post("/workspaces/{workspace}/{id}/versions", h.nameVersion)
		r.Post("/workspaces/{workspace}/{id}/versions/{versionId}/restore", h.restore)
		r.With(plus).Get("/", h.list)
		r.With(plus).Get("/trash", h.trash)
		r.With(plus).Get("/{id}/versions", h.history)
		r.With(plus).Get("/{id}/versions/{versionId}", h.previewVersion)
		r.With(plus).Get("/{id}/versions/{versionId}/assets/{fileId}", h.getPersonalAsset)
		r.Post("/{id}/versions", h.nameVersion)
		r.Post("/{id}/versions/{versionId}/restore", h.restore)
		r.With(plus).Get("/{id}", h.open)
		r.Post("/", h.create)
		r.Put("/{id}", h.save)
		r.With(plus).Put("/{id}/assets/{fileId}", h.uploadPersonalAsset)
		r.With(plus).Get("/{id}/assets/{fileId}", h.getPersonalAsset)
		r.Patch("/{id}/rename", h.rename)
		r.Delete("/{id}", h.delete)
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
		CanvasID: chi.URLParam(r, "id"), ExpectedRevision: body.ExpectedRevision, StudioRoomID: body.StudioRoomID,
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

func (h *Handler) rename(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title            string `json:"title"`
		ExpectedRevision int64  `json:"expectedRevision"`
		MutationID       string `json:"mutationId"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		response.Error(w, err)
		return
	}
	cmd := application.RevisionCommand{CanvasID: chi.URLParam(r, "id"), MutationID: body.MutationID, ExpectedRevision: body.ExpectedRevision}
	drawing, err := h.service.RenameScoped(r.Context(), owner(r), chi.URLParam(r, "workspace"), cmd, body.Title)
	if err != nil {
		h.failure(w, r, "rename", err)
		return
	}
	response.OK(w, map[string]any{"canvas": toScopedCanvas(drawing)})
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(params) != 2 || len(params["expectedRevision"]) != 1 || len(params["mutationId"]) != 1 {
		response.Error(w, appErrors.NewBadRequest("Provide expectedRevision and mutationId once"))
		return
	}
	revision, err := strconv.ParseInt(params.Get("expectedRevision"), 10, 64)
	if err != nil {
		response.Error(w, application.Validation("Invalid expectedRevision"))
		return
	}
	cmd := application.RevisionCommand{CanvasID: chi.URLParam(r, "id"), MutationID: params.Get("mutationId"), ExpectedRevision: revision}
	var d domain.Drawing
	if workspace := chi.URLParam(r, "workspace"); workspace != "" {
		d, err = h.service.DeleteTeam(r.Context(), owner(r), workspace, cmd)
	} else {
		d, err = h.service.Delete(r.Context(), owner(r), cmd)
	}
	if err != nil {
		h.failure(w, r, "delete", err)
		return
	}
	response.OK(w, map[string]any{"id": d.ID, "revision": d.Revision, "deletedAt": d.DeletedAt.UnixMilli()})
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
	h.listPage(w, r, false)
}

func (h *Handler) trash(w http.ResponseWriter, r *http.Request) {
	h.listPage(w, r, true)
}

func (h *Handler) listPage(w http.ResponseWriter, r *http.Request, deleted bool) {
	cursorScope := owner(r)
	if deleted {
		cursorScope = "trash:" + cursorScope
	}
	query, cursor, err := parsePage(r, cursorScope, time.Now().UTC())
	if err != nil {
		response.Error(w, err)
		return
	}
	query.Deleted = deleted
	items, err := h.service.List(r.Context(), owner(r), query)
	if err != nil {
		h.failure(w, r, "list", err)
		return
	}
	writeCanvasPage(w, items, query.Limit, cursor, func(item domain.Metadata) (canvasDTO, time.Time) {
		return toCanvas(item), item.UpdatedAt
	})
}

func (h *Handler) history(w http.ResponseWriter, r *http.Request) {
	params, err := url.ParseQuery(r.URL.RawQuery)
	after := params.Get("cursor")
	workspace := chi.URLParam(r, "workspace")
	if err != nil || len(params["cursor"]) > 1 || len(params["limit"]) > 1 ||
		(after != "" && !application.UUID(after) && !(workspace != "" && after == domain.RetainedVersion)) {
		response.Error(w, appErrors.NewBadRequest("Invalid history cursor"))
		return
	}
	limit := 30
	if raw := params.Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 50 {
			response.Error(w, appErrors.NewBadRequest("History limit must be between 1 and 50"))
			return
		}
	}
	items, err := h.service.ScopedHistory(r.Context(), owner(r), workspace, chi.URLParam(r, "id"), after, limit)
	if err != nil {
		h.failure(w, r, "history", err)
		return
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		next = &items[limit-1].ID
	}
	out := make([]map[string]any, 0, len(items))
	for _, v := range items {
		out = append(out, versionMetadata(v))
	}
	response.OK(w, map[string]any{"items": out, "nextCursor": next})
}

func versionMetadata(v domain.Version) map[string]any {
	return map[string]any{"id": v.ID, "title": v.Title, "label": v.DisplayLabel(), "actorName": v.ActorName,
		"sourceRevision": v.SourceRevision, "createdAt": v.CreatedAt.UnixMilli()}
}

func (h *Handler) nameVersion(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name             string `json:"name"`
		ExpectedRevision int64  `json:"expectedRevision"`
		MutationID       string `json:"mutationId"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		response.Error(w, err)
		return
	}
	cmd := application.RevisionCommand{CanvasID: chi.URLParam(r, "id"), ExpectedRevision: body.ExpectedRevision, MutationID: body.MutationID}
	version, err := h.service.NameScopedCheckpoint(r.Context(), owner(r), chi.URLParam(r, "workspace"), cmd, body.Name)
	if err != nil {
		h.failure(w, r, "named_checkpoint", err)
		return
	}
	response.OK(w, map[string]any{"version": versionMetadata(version)})
}

func (h *Handler) previewVersion(w http.ResponseWriter, r *http.Request) {
	version, payload, err := h.service.ScopedPreviewVersion(r.Context(), owner(r), chi.URLParam(r, "workspace"), chi.URLParam(r, "id"), chi.URLParam(r, "versionId"))
	if err != nil {
		h.failure(w, r, "preview_version", err)
		return
	}
	response.OK(w, map[string]any{"version": versionMetadata(version), "payload": payload})
}

func (h *Handler) restore(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ExpectedRevision int64  `json:"expectedRevision"`
		MutationID       string `json:"mutationId"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		response.Error(w, err)
		return
	}
	cmd := application.RevisionCommand{CanvasID: chi.URLParam(r, "id"), MutationID: body.MutationID, ExpectedRevision: body.ExpectedRevision}
	drawing, payload, err := h.service.ScopedRestore(r.Context(), owner(r), chi.URLParam(r, "workspace"), cmd, chi.URLParam(r, "versionId"))
	if err != nil {
		h.failure(w, r, "restore", err)
		return
	}
	response.OK(w, map[string]any{"canvas": toScopedCanvas(drawing), "payload": payload})
}
