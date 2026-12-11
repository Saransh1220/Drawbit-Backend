package interfaces

import (
	"context"
	"io"
	"net/http"
	"strconv"

	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
)

type studioAssetStore interface {
	PutStudioAsset(context.Context, domain.StudioManager, string, string, []byte, []byte) error
	ReadStudioAsset(context.Context, string, [32]byte, string) ([]byte, error)
}

func (h *Handler) putStudioAsset(rooms studioAssetStore, guestWrite bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		room, id := chi.URLParam(r, "room"), chi.URLParam(r, "fileId")
		if !studioRoomID(room) || !domain.IsValidFileID(id) {
			response.Error(w, api.NewNotFound("Session image"))
			return
		}
		const limit = domain.MaxAssetBytes + 28
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if err != nil {
			response.Error(w, application.PayloadTooLarge(limit))
			return
		}
		if len(data) < 29 {
			response.Error(w, api.NewBadRequest("Expected an encrypted session image"))
			return
		}
		manager := studioManager(r)
		var guest []byte
		if guestWrite {
			_, digest, ok := studioGuestCredentials(w, r)
			if !ok {
				return
			}
			manager = domain.StudioManager{}
			guest = digest[:]
		}
		if err := rooms.PutStudioAsset(r.Context(), manager, room, id, guest, data); err != nil {
			h.failure(w, r, "studio_asset_upload", err)
			return
		}
		response.NoContent(w)
	}
}

func (h *Handler) readStudioAsset(rooms studioAssetStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		room, guest, ok := studioGuestCredentials(w, r)
		if !ok {
			return
		}
		id := chi.URLParam(r, "fileId")
		if !domain.IsValidFileID(id) {
			response.Error(w, api.NewNotFound("Session image"))
			return
		}
		data, err := rooms.ReadStudioAsset(r.Context(), room, guest, id)
		if err != nil {
			h.failure(w, r, "studio_asset_read", err)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(data)
	}
}
