package interfaces

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"
	"unicode/utf8"

	auth "github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/drawbit/backend/internal/modules/workspace/application"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
)

type Handler struct{ service *application.Service }

func New(service *application.Service) *Handler { return &Handler{service: service} }
func (h *Handler) RegisterRoutes(r chi.Router, requireAuth func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(privateRequest, requireAuth)
		r.Get("/me/invites", h.inbox)
		r.With(validPath("invite")).Post("/invites/{invite}/accept", h.accept)
		r.With(validPath("invite")).Post("/invites/{invite}/accept-link", h.acceptLink)
		r.With(validPath("invite")).Post("/invites/{invite}/decline", h.decline)
	})
	r.Route("/workspaces", func(r chi.Router) {
		r.Use(privateRequest, requireAuth)
		r.Get("/", h.list)
		r.Post("/", h.create)
		r.Route("/{workspace}", func(r chi.Router) {
			r.Use(validPath("workspace"))
			r.Get("/", h.get)
			r.Patch("/", h.patch)
			r.Get("/folders", h.folders)
			r.Post("/folders", h.folderWrite)
			r.With(validPath("folder")).Patch("/folders/{folder}", h.folderWrite)
			r.With(validPath("folder")).Delete("/folders/{folder}", h.folderDelete)
			r.With(validPath("folder")).Get("/folders/{folder}/impact", h.folderImpact)
			r.Get("/members", h.members)
			r.Get("/activity", h.activity)
			r.With(validPath("member")).Patch("/members/{member}", h.memberRole)
			r.With(validPath("member")).Delete("/members/{member}", h.memberRemove)
			r.Post("/leave", h.leave)
			r.Get("/invites", h.invites)
			r.Post("/invites", h.inviteCreate)
			r.With(validPath("invite")).Post("/invites/{invite}/link", h.inviteLink)
			r.With(validPath("invite")).Delete("/invites/{invite}", h.inviteRevoke)
		})
	})
}
func privateRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
func validPath(key string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !application.ValidID(chi.URLParam(r, key)) {
				response.Error(w, api.NewNotFound("Resource"))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
func decode(w http.ResponseWriter, r *http.Request, out any) error {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return &api.AppError{Code: "UNSUPPORTED_MEDIA_TYPE", Message: "Expected application/json", HTTPStatus: http.StatusUnsupportedMediaType}
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return &api.AppError{Code: "PAYLOAD_TOO_LARGE", Message: "Workspace request exceeds 8 KiB", HTTPStatus: http.StatusRequestEntityTooLarge}
	}
	raw = bytes.TrimSpace(raw)
	if err != nil || len(raw) == 0 || raw[0] != '{' || !json.Valid(raw) || !utf8.Valid(raw) {
		return api.NewBadRequest("Expected one valid UTF-8 JSON object")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err = d.Decode(out); err != nil {
		return api.NewBadRequest("Workspace request contains unsupported fields or values")
	}
	return nil
}
func actor(r *http.Request) string {
	id, _ := r.Context().Value(auth.ContextKeyUserID).(string)
	return id
}
func workspace(r *http.Request) string { return chi.URLParam(r, "workspace") }
func reply(w http.ResponseWriter, data any, err error) {
	if err != nil {
		response.Error(w, err)
		return
	}
	response.OK(w, data)
}
func cursor(r *http.Request) (string, error) {
	q := r.URL.Query()
	values := q["cursor"]
	if len(q) == 0 {
		return "", nil
	}
	if len(q) != 1 || len(values) != 1 || len(values[0]) > 64 || values[0] == "" {
		return "", api.NewBadRequest("Invalid cursor")
	}
	// IDs are opaque to the UI; older persisted workspace and folder IDs can be non-UUID.
	return values[0], nil
}

const pageSize = 50

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	c, err := cursor(r)
	if err != nil {
		response.Error(w, err)
		return
	}
	items, err := h.service.List(r.Context(), actor(r), c, pageSize+1)
	var next *string
	if len(items) > pageSize {
		next = &items[pageSize-1].ID
		items = items[:pageSize]
	}
	reply(w, map[string]any{"items": items, "nextCursor": next}, err)
}
func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	item, err := h.service.Get(r.Context(), actor(r), workspace(r))
	reply(w, item, err)
}
func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var input application.WorkspaceInput
	if err := decode(w, r, &input); err != nil {
		response.Error(w, err)
		return
	}
	item, err := h.service.Create(r.Context(), actor(r), input)
	if err != nil {
		response.Error(w, err)
		return
	}
	response.Created(w, item)
}
func (h *Handler) patch(w http.ResponseWriter, r *http.Request) {
	var input application.WorkspaceInput
	if err := decode(w, r, &input); err != nil {
		response.Error(w, err)
		return
	}
	item, err := h.service.Update(r.Context(), actor(r), workspace(r), input)
	reply(w, item, err)
}
func (h *Handler) folders(w http.ResponseWriter, r *http.Request) {
	c, err := cursor(r)
	if err != nil {
		response.Error(w, err)
		return
	}
	items, err := h.service.Folders(r.Context(), actor(r), workspace(r), c, pageSize+1)
	var next *string
	if len(items) > pageSize {
		next = &items[pageSize-1].ID
		items = items[:pageSize]
	}
	reply(w, map[string]any{"items": items, "nextCursor": next}, err)
}
func (h *Handler) folderWrite(w http.ResponseWriter, r *http.Request) {
	var input application.FolderInput
	if err := decode(w, r, &input); err != nil {
		response.Error(w, err)
		return
	}
	item, err := h.service.SaveFolder(r.Context(), actor(r), workspace(r), chi.URLParam(r, "folder"), input)
	if err == nil && r.Method == http.MethodPost {
		response.Created(w, item)
		return
	}
	reply(w, item, err)
}
func (h *Handler) folderDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "folder")
	var input application.FolderDeleteInput
	if r.ContentLength != 0 {
		if err := decode(w, r, &input); err != nil {
			response.Error(w, err)
			return
		}
	}
	err := h.service.DeleteFolder(r.Context(), actor(r), workspace(r), id, input)
	reply(w, map[string]string{"id": id}, err)
}

func (h *Handler) folderImpact(w http.ResponseWriter, r *http.Request) {
	impact, err := h.service.FolderImpact(r.Context(), actor(r), workspace(r), chi.URLParam(r, "folder"))
	reply(w, impact, err)
}
