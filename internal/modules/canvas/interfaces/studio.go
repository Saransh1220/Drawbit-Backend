package interfaces

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/drawbit/backend/internal/gateway/middleware"
	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const studioCreateBytes = 1_601_500
const studioAdmissionBytes = 2048

type StudioRepository interface {
	CreateStudio(context.Context, domain.StudioCreate) (domain.StudioRoom, error)
	CreateStudioDraft(context.Context, domain.StudioCreate) (domain.StudioRoom, error)
	StudioAccountName(context.Context, string) (string, error)
	RotateStudioLink(context.Context, domain.StudioManager, string, int, [32]byte) (domain.StudioRoom, error)
	EndStudio(context.Context, domain.StudioManager, string) error
	JoinStudio(context.Context, domain.StudioJoin) (domain.StudioGuestView, error)
	ResumeStudio(context.Context, string, [32]byte, bool) (domain.StudioGuestView, error)
	SetStudioReplayCapability(context.Context, string, [32]byte, bool, int) error
	RenewStudioAdmission(context.Context, string, [32]byte) (time.Time, error)
	LeaveStudio(context.Context, string, [32]byte) error
	StudioGuests(context.Context, domain.StudioManager, string) ([]domain.StudioGuest, error)
	AppendStudioUpdate(context.Context, string, [32]byte, string, []byte) error
	ReadStudioUpdates(context.Context, string, [32]byte, int) ([]domain.StudioUpdate, int, error)
}

func (h *Handler) RegisterStudioRoutes(r chi.Router, auth func(http.Handler) http.Handler, origins []string, rooms StudioRepository, prune bool, bus *StudioBus) {
	if h.service == nil {
		return
	}
	limiter := middleware.NewIPRateLimiter(5, 20)
	relay := newStudioRelay(rooms)
	relay.bus = bus
	draftLimit := middleware.NewIPRateLimiter(0.05, 4)
	manage := studioManagement(auth)
	r.Route("/live-sessions", func(r chi.Router) {
		r.Use(studioOrigin(origins))
		r.Use(limiter.Limit)
		r.Get("/{room}/socket", relay.connect)
		if checkpoints, ok := rooms.(studioCheckpointStore); ok {
			r.With(manage).Put("/{room}/checkpoint", h.writeStudioCheckpoint(checkpoints, prune))
			r.Get("/{room}/admission/checkpoint", h.readStudioCheckpoint(checkpoints, prune))
		}
		if assets, ok := rooms.(studioAssetStore); ok {
			r.With(manage).Put("/{room}/assets/{fileId}", h.putStudioAsset(assets, false))
			r.Put("/{room}/admission/assets/{fileId}", h.putStudioAsset(assets, true))
			r.Get("/{room}/assets/{fileId}", h.readStudioAsset(assets))
		}
		r.With(h.private, auth).Post("/", h.createStudio(rooms, false))
		r.With(draftLimit.Limit).Post("/draft", h.createStudio(rooms, true))
		r.With(manage).Post("/{room}/rotate-link", h.rotateStudio(rooms))
		r.With(manage).Delete("/{room}", h.endStudio(rooms))
		r.Post("/{room}/join", h.joinStudio(rooms, false))
		r.With(h.private, auth).Post("/{room}/join/account", h.joinStudio(rooms, true))
		r.Post("/{room}/admission/resume", h.resumeStudio(rooms, true))
		r.Post("/{room}/admission/status", h.resumeStudio(rooms, false))
		r.With(manage).Post("/{room}/participants", h.studioParticipants(rooms))
		r.Delete("/{room}/admission", h.leaveStudio(rooms))
	})
}

func studioOrigin(origins []string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			values := r.Header.Values("Origin")
			if len(values) != 1 || values[0] == "" || values[0] == "null" || !slices.Contains(origins, values[0]) {
				response.Error(w, api.NewForbidden("Live session origin is not allowed"))
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func studioRoomID(id string) bool {
	return application.UUID(id) && uuid.MustParse(id).Version() == 4
}

func (h *Handler) createStudio(rooms StudioRepository, draft bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RoomID           string  `json:"roomId"`
			CanvasID         string  `json:"canvasId"`
			WorkspaceID      *string `json:"workspaceId"`
			ExpectedRevision int64   `json:"expectedRevision"`
			IncludesNotes    bool    `json:"includesNotes"`
			HostSecret       string  `json:"hostSecret"`
			SealedSnapshot   string  `json:"sealedSnapshot"`
			LinkSecret       string  `json:"linkSecret"`
		}
		if err := decodeBoundedBody(w, r, &body, studioCreateBytes); err != nil {
			response.Error(w, err)
			return
		}
		if !studioRoomID(body.RoomID) || (draft && (body.CanvasID != "" || body.WorkspaceID != nil || body.ExpectedRevision != 0)) ||
			(!draft && (!application.UUID(body.CanvasID) || body.HostSecret != "" ||
				(body.WorkspaceID != nil && !application.UUID(*body.WorkspaceID)) ||
				body.ExpectedRevision < 1 || body.ExpectedRevision > domain.MaxRevision)) {
			response.Error(w, api.NewBadRequest("Expected a room ID and matching source details"))
			return
		}
		link, secretOK := domain.StudioSecretDigest(body.LinkSecret)
		ciphertext, snapshotOK := domain.DecodeStudioSnapshot(body.SealedSnapshot)
		if !secretOK || !snapshotOK {
			response.Error(w, api.NewBadRequest("Expected an encoded invite secret and an encrypted snapshot"))
			return
		}
		cmd := domain.StudioCreate{
			ID: body.RoomID, HostID: owner(r),
			Source:        domain.StudioSource{CanvasID: body.CanvasID, WorkspaceID: body.WorkspaceID, Revision: body.ExpectedRevision},
			IncludesNotes: body.IncludesNotes, Ciphertext: ciphertext, LinkDigest: link,
		}
		create := rooms.CreateStudio
		if draft {
			host, ok := domain.StudioSecretDigest(body.HostSecret)
			if !ok || host == link {
				response.Error(w, api.NewBadRequest("Expected a separate host credential"))
				return
			}
			cmd.HostDigest = host[:]
			create = rooms.CreateStudioDraft
		}
		made, err := create(r.Context(), cmd)
		if err != nil {
			h.failure(w, r, "studio_create", err)
			return
		}
		response.Created(w, made)
	}
}

func (h *Handler) rotateStudio(rooms StudioRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		room := chi.URLParam(r, "room")
		var body struct {
			ExpectedGeneration int    `json:"expectedGeneration"`
			LinkSecret         string `json:"linkSecret"`
		}
		if err := decodeBoundedBody(w, r, &body, studioAdmissionBytes); err != nil {
			response.Error(w, err)
			return
		}
		digest, valid := domain.StudioSecretDigest(body.LinkSecret)
		if !studioRoomID(room) || !valid || body.ExpectedGeneration < 1 || body.ExpectedGeneration >= 2_147_483_647 {
			response.Error(w, api.NewBadRequest("Expected a room ID, link generation, and new invite secret"))
			return
		}
		result, err := rooms.RotateStudioLink(r.Context(), studioManager(r), room, body.ExpectedGeneration, digest)
		if err != nil {
			h.failure(w, r, "studio_rotate", err)
			return
		}
		response.OK(w, result)
	}
}

func (h *Handler) endStudio(rooms StudioRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		room := chi.URLParam(r, "room")
		if !studioRoomID(room) {
			response.Error(w, api.NewNotFound("Live session"))
			return
		}
		if err := rooms.EndStudio(r.Context(), studioManager(r), room); err != nil {
			h.failure(w, r, "studio_end", err)
			return
		}
		response.NoContent(w)
	}
}

func (h *Handler) joinStudio(rooms StudioRepository, signedIn bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		room := chi.URLParam(r, "room")
		var body struct {
			DisplayName string `json:"displayName"`
			LinkSecret  string `json:"linkSecret"`
			GuestSecret string `json:"guestSecret"`
		}
		if err := decodeBoundedBody(w, r, &body, studioAdmissionBytes); err != nil {
			response.Error(w, err)
			return
		}
		name, nameOK := domain.StudioDisplayName(body.DisplayName)
		if signedIn {
			var err error
			name, err = rooms.StudioAccountName(r.Context(), owner(r))
			if err != nil {
				h.failure(w, r, "studio_profile", err)
				return
			}
			nameOK = true
		}
		link, linkOK := domain.StudioSecretDigest(body.LinkSecret)
		guest, guestOK := domain.StudioSecretDigest(body.GuestSecret)
		if !studioRoomID(room) || !linkOK {
			response.Error(w, api.NewNotFound("Live session"))
			return
		}
		if !nameOK || !guestOK || guest == link {
			response.Error(w, api.NewBadRequest("Expected a display name and a separate guest credential"))
			return
		}
		cmd := domain.StudioJoin{RoomID: room, Name: name, LinkDigest: link, CredentialDigest: guest,
			ReplayRequested: r.URL.Query().Get("replay") == "2"}
		if signedIn {
			// One opaque roster identity per account and room, separate from tab admission.
			cmd.PresenceID = uuid.NewSHA1(uuid.MustParse(room), []byte(owner(r))).String()
		}
		result, err := rooms.JoinStudio(r.Context(), cmd)
		if err != nil {
			h.failure(w, r, "studio_join", err)
			return
		}
		response.OK(w, result)
	}
}

func studioGuestCredentials(w http.ResponseWriter, r *http.Request) (string, [32]byte, bool) {
	room := chi.URLParam(r, "room")
	secret, hasScheme := strings.CutPrefix(r.Header.Get("Authorization"), "Room ")
	digest, valid := domain.StudioSecretDigest(secret)
	if !hasScheme || !valid || !studioRoomID(room) {
		response.Error(w, api.NewNotFound("Live session"))
		return "", [32]byte{}, false
	}
	return room, digest, true
}

func (h *Handler) resumeStudio(rooms StudioRepository, snapshot bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		room, digest, ok := studioGuestCredentials(w, r)
		if !ok {
			return
		}
		view, err := rooms.ResumeStudio(r.Context(), room, digest, snapshot)
		if err != nil {
			h.failure(w, r, "studio_resume", err)
			return
		}
		if snapshot && view.ReplayFloor > 0 && r.URL.Query().Get("replay") != "2" {
			response.Error(w, api.NewBadRequest("Update Drawbit to open this Studio room."))
			return
		}
		response.OK(w, view)
	}
}

func (h *Handler) leaveStudio(rooms StudioRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		room, digest, ok := studioGuestCredentials(w, r)
		if !ok {
			return
		}
		if err := rooms.LeaveStudio(r.Context(), room, digest); err != nil {
			h.failure(w, r, "studio_leave", err)
			return
		}
		response.NoContent(w)
	}
}

func (h *Handler) studioParticipants(rooms StudioRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		room := chi.URLParam(r, "room")
		if !studioRoomID(room) {
			response.Error(w, api.NewNotFound("Live session"))
			return
		}
		guests, err := rooms.StudioGuests(r.Context(), studioManager(r), room)
		if err != nil {
			h.failure(w, r, "studio_participants", err)
			return
		}
		response.OK(w, guests)
	}
}

func studioManagement(auth func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		signedIn := auth(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "StudioHost "); ok {
				if _, valid := domain.StudioSecretDigest(secret); !valid {
					response.Error(w, api.NewUnauthorized("Invalid studio host credential"))
					return
				}
				next.ServeHTTP(w, r)
				return
			}
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
				response.Error(w, api.NewUnauthorized("Studio host authorization required"))
				return
			}
			signedIn.ServeHTTP(w, r)
		})
	}
}

func studioManager(r *http.Request) domain.StudioManager {
	if secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "StudioHost "); ok {
		digest, _ := domain.StudioSecretDigest(secret)
		return domain.StudioManager{Digest: digest[:]}
	}
	return domain.StudioManager{AccountID: owner(r)}
}
