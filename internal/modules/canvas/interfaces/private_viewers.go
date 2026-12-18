package interfaces

import (
	"net/http"

	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
)

func (h *Handler) privateViewers(w http.ResponseWriter, r *http.Request) {
	viewers, err := h.service.ListPrivateViewers(r.Context(), owner(r), chi.URLParam(r, "workspace"), chi.URLParam(r, "id"))
	if err != nil {
		h.failure(w, r, "list_private_viewers", err)
		return
	}
	response.OK(w, map[string]any{"viewerIds": viewers})
}

func (h *Handler) grantPrivateViewer(w http.ResponseWriter, r *http.Request) {
	h.setPrivateViewer(w, r, true)
}

func (h *Handler) revokePrivateViewer(w http.ResponseWriter, r *http.Request) {
	h.setPrivateViewer(w, r, false)
}

func (h *Handler) setPrivateViewer(w http.ResponseWriter, r *http.Request, grant bool) {
	err := h.service.SetPrivateViewer(r.Context(), owner(r), chi.URLParam(r, "workspace"), chi.URLParam(r, "id"),
		chi.URLParam(r, "member"), grant)
	if err != nil {
		h.failure(w, r, "set_private_viewer", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
