package interfaces

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/drawbit/backend/internal/modules/architecture/application"
	"github.com/drawbit/backend/internal/modules/architecture/domain"
	authHTTP "github.com/drawbit/backend/internal/modules/auth/interfaces"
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
	r.Route("/architecture/components", func(r chi.Router) {
		// Public catalog reads so signed-out users, guests, and Studio viewers can render icons.
		r.Get("/", h.list)
		r.Get("/bundle", h.bundle)
		r.Get("/{slug}", h.getLatest)
		r.Get("/{slug}/revisions/{revision}", h.getRevision)

		// Admin mutations verify both JWT (middleware) and live DB is_admin AND NOT is_anonymous (tx).
		r.With(requireAuth).Post("/", h.create)
		r.With(requireAuth).Post("/{slug}/revisions", h.publishRevision)
		r.With(requireAuth).Patch("/{slug}", h.update)
	})
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	includeDeprecated := r.URL.Query().Get("includeDeprecated") == "true"
	includeStrokes := r.URL.Query().Get("include") == "strokes"

	if includeStrokes {
		res, err := h.service.ListManifestWithStrokes(r.Context(), includeDeprecated)
		if err != nil {
			h.writeError(w, err)
			return
		}
		if writeConditionalHeaders(w, r, res.ETag, "public, max-age=0, must-revalidate") {
			return
		}
		response.OK(w, map[string]any{"components": res.Components})
		return
	}

	res, err := h.service.ListManifest(r.Context(), includeDeprecated)
	if err != nil {
		h.writeError(w, err)
		return
	}
	if writeConditionalHeaders(w, r, res.ETag, "public, max-age=0, must-revalidate") {
		return
	}
	response.OK(w, map[string]any{"components": res.Components})
}

func (h *Handler) bundle(w http.ResponseWriter, r *http.Request) {
	res, err := h.service.GetBundle(r.Context(), r.URL.Query().Get("refs"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	if res.AllPinned {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	response.OK(w, map[string]any{
		"components": res.Components,
		"missing":    res.Missing,
	})
}

func (h *Handler) getLatest(w http.ResponseWriter, r *http.Request) {
	res, err := h.service.GetLatest(r.Context(), chi.URLParam(r, "slug"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	if writeConditionalHeaders(w, r, res.ETag, "public, max-age=0, must-revalidate") {
		return
	}
	response.OK(w, res.Component)
}

func (h *Handler) getRevision(w http.ResponseWriter, r *http.Request) {
	rawRev := chi.URLParam(r, "revision")
	if strings.HasPrefix(rawRev, "0") || strings.ContainsAny(rawRev, "+-") {
		h.writeError(w, domain.ValidationError("revision must be a positive 32-bit integer"))
		return
	}
	rev, err := strconv.ParseInt(rawRev, 10, 32)
	if err != nil || rev < 1 {
		h.writeError(w, domain.ValidationError("revision must be a positive 32-bit integer"))
		return
	}
	res, err := h.service.GetRevision(r.Context(), chi.URLParam(r, "slug"), int(rev))
	if err != nil {
		h.writeError(w, err)
		return
	}
	if writeConditionalHeaders(w, r, res.ETag, "public, max-age=31536000, immutable") {
		return
	}
	response.OK(w, res.Component)
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	actorID, _ := r.Context().Value(authHTTP.ContextKeyUserID).(string)
	var body createComponentRequest
	if err := decodeStrictJSON(w, r, &body); err != nil {
		response.Error(w, err)
		return
	}
	created, err := h.service.CreateComponent(r.Context(), actorID, domain.CreateComponentInput{
		Slug:          body.Slug,
		Label:         body.Label,
		Description:   body.Description,
		Category:      body.Category,
		Provider:      body.Provider,
		Kind:          body.Kind,
		Keywords:      body.Keywords,
		Aliases:       body.Aliases,
		DefaultWidth:  body.DefaultWidth,
		DefaultHeight: body.DefaultHeight,
		Featured:      body.Featured,
		Strokes:       body.Strokes,
	})
	if err != nil {
		h.writeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	response.Created(w, created)
}

func (h *Handler) publishRevision(w http.ResponseWriter, r *http.Request) {
	actorID, _ := r.Context().Value(authHTTP.ContextKeyUserID).(string)
	var body publishRevisionRequest
	if err := decodeStrictJSON(w, r, &body); err != nil {
		response.Error(w, err)
		return
	}
	created, err := h.service.PublishRevision(r.Context(), actorID, chi.URLParam(r, "slug"), body.Strokes)
	if err != nil {
		h.writeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	response.Created(w, created)
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	actorID, _ := r.Context().Value(authHTTP.ContextKeyUserID).(string)
	var body updateComponentRequest
	if err := decodeStrictJSON(w, r, &body); err != nil {
		response.Error(w, err)
		return
	}
	updated, err := h.service.UpdateComponent(r.Context(), actorID, chi.URLParam(r, "slug"), domain.UpdateComponentInput{
		Label:         body.Label,
		Description:   body.Description,
		Category:      body.Category,
		Provider:      body.Provider,
		Keywords:      body.Keywords,
		Aliases:       body.Aliases,
		DefaultWidth:  body.DefaultWidth,
		DefaultHeight: body.DefaultHeight,
		Status:        body.Status,
		Featured:      body.Featured,
	})
	if err != nil {
		h.writeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	response.OK(w, updated)
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, target any) error {
	if ct := r.Header.Get("Content-Type"); ct != "" {
		mediaType, _, err := mime.ParseMediaType(ct)
		if err != nil || mediaType != "application/json" {
			return &appErrors.AppError{
				Code:       appErrors.ErrCodeBadRequest,
				Message:    "Content-Type must be application/json",
				HTTPStatus: http.StatusUnsupportedMediaType,
			}
		}
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, domain.MaxJSONRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return appErrors.NewBadRequest("Invalid architecture component payload.")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return appErrors.NewBadRequest("Invalid architecture component payload.")
	}
	return nil
}

func writeConditionalHeaders(w http.ResponseWriter, r *http.Request, etag, cacheControl string) bool {
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("ETag", etag)
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	return false
}

func etagMatches(header, etag string) bool {
	if header == "" || etag == "" {
		return false
	}
	for _, candidate := range strings.Split(header, ",") {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "*" {
			return true
		}
		trimmed = strings.TrimPrefix(trimmed, "W/")
		if trimmed == etag {
			return true
		}
	}
	return false
}

func (h *Handler) writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrValidation):
		response.Error(w, appErrors.NewBadRequest(strings.TrimPrefix(err.Error(), domain.ErrValidation.Error()+": ")))
	case errors.Is(err, domain.ErrForbidden):
		response.Error(w, appErrors.NewForbidden(domain.ErrForbidden.Error()))
	case errors.Is(err, domain.ErrNotFound):
		response.Error(w, appErrors.NewNotFound("Architecture component"))
	case errors.Is(err, domain.ErrRevisionNotFound):
		response.Error(w, appErrors.NewNotFound("Architecture component revision"))
	case errors.Is(err, domain.ErrConflict):
		response.Error(w, appErrors.NewConflict("An architecture component with that slug already exists."))
	default:
		response.Error(w, appErrors.NewInternal("Could not process architecture component request.", err))
	}
}
