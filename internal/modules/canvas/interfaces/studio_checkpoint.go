package interfaces

import (
	"context"
	"encoding/base64"
	"net/http"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
)

type studioCheckpointStore interface {
	WriteStudioCheckpoint(context.Context, string, domain.StudioManager, domain.StudioCheckpoint) error
	ReadStudioCheckpoint(context.Context, string, [32]byte) (domain.StudioCheckpoint, error)
}

type studioCheckpointBody struct {
	Through    int    `json:"through"`
	Ciphertext string `json:"ciphertext"`
}

func (h *Handler) writeStudioCheckpoint(store studioCheckpointStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		room := chi.URLParam(r, "room")
		if !studioRoomID(room) {
			response.Error(w, api.NewNotFound("Live session"))
			return
		}
		var body studioCheckpointBody
		if err := decodeBoundedBody(w, r, &body, studioCreateBytes); err != nil {
			response.Error(w, err)
			return
		}
		encrypted, valid := domain.DecodeStudioSnapshot(body.Ciphertext)
		if !valid || body.Through < 1 || body.Through > domain.StudioMaxUpdates {
			response.Error(w, api.NewBadRequest("Expected an encrypted checkpoint and accepted update position"))
			return
		}
		err := store.WriteStudioCheckpoint(r.Context(), room, studioManager(r), domain.StudioCheckpoint{
			Through: body.Through, Ciphertext: encrypted,
		})
		if err != nil {
			h.failure(w, r, "studio_checkpoint_write", err)
			return
		}
		response.NoContent(w)
	}
}

func (h *Handler) readStudioCheckpoint(store studioCheckpointStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		room, digest, ok := studioGuestCredentials(w, r)
		if !ok {
			return
		}
		checkpoint, err := store.ReadStudioCheckpoint(r.Context(), room, digest)
		if err != nil {
			h.failure(w, r, "studio_checkpoint_read", err)
			return
		}
		response.OK(w, studioCheckpointBody{
			Through: checkpoint.Through, Ciphertext: base64.RawURLEncoding.EncodeToString(checkpoint.Ciphertext),
		})
	}
}
