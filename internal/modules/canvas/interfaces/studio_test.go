package interfaces

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	authHTTP "github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type fakeStudioStore struct {
	created domain.StudioCreate
	joined  domain.StudioJoin
	digest  [32]byte
	fail    bool
}

type fakeStudioCheckpoints struct {
	fakeStudioStore
	checkpoint domain.StudioCheckpoint
}

func (s *fakeStudioCheckpoints) WriteStudioCheckpoint(_ context.Context, _ string, _ domain.StudioManager, checkpoint domain.StudioCheckpoint) error {
	s.checkpoint = checkpoint
	return nil
}

func (s *fakeStudioCheckpoints) ReadStudioCheckpoint(_ context.Context, _ string, _ [32]byte, _ bool) (domain.StudioCheckpoint, error) {
	return s.checkpoint, nil
}

func TestStudioCheckpointPruningGate(t *testing.T) {
	const origin = "http://localhost:3001"
	secret := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	path := "/live-sessions/" + uuid.NewString() + "/checkpoint"
	payload, err := json.Marshal(map[string]any{
		"through": 10, "base": 4, "baseDigest": secret,
		"ciphertext": base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{9}, 29)),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		store := &fakeStudioCheckpoints{}
		h := NewHandler(&application.Service{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		router := chi.NewRouter()
		h.RegisterStudioRoutes(router, func(next http.Handler) http.Handler { return next }, []string{origin}, store, enabled, nil)
		req := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(payload))
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "StudioHost "+secret)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != http.StatusNoContent || store.checkpoint.Through != 10 || (len(store.checkpoint.BaseDigest) == 32) != enabled {
			t.Fatalf("pruning=%v: status %d with checkpoint position %d and digest size %d",
				enabled, out.Code, store.checkpoint.Through, len(store.checkpoint.BaseDigest))
		}
	}
}

func (s *fakeStudioStore) CreateStudio(_ context.Context, cmd domain.StudioCreate) (domain.StudioRoom, error) {
	s.created = cmd
	return domain.StudioRoom{ID: cmd.ID, LinkGeneration: 1}, s.err()
}
func (s *fakeStudioStore) RotateStudioLink(_ context.Context, _ domain.StudioManager, id string, generation int, digest [32]byte) (domain.StudioRoom, error) {
	s.digest = digest
	return domain.StudioRoom{ID: id, LinkGeneration: generation + 1}, s.err()
}
func (s *fakeStudioStore) EndStudio(_ context.Context, _ domain.StudioManager, _ string) error {
	return s.err()
}
func (s *fakeStudioStore) JoinStudio(_ context.Context, cmd domain.StudioJoin) (domain.StudioGuestView, error) {
	s.joined = cmd
	return domain.StudioGuestView{RoomID: cmd.RoomID}, s.err()
}
func (s *fakeStudioStore) ResumeStudio(_ context.Context, id string, digest [32]byte, _ bool) (domain.StudioGuestView, error) {
	s.digest = digest
	return domain.StudioGuestView{RoomID: id}, s.err()
}
func (s *fakeStudioStore) RenewStudioAdmission(_ context.Context, _ string, _ [32]byte) (time.Time, error) {
	return time.Time{}, s.err()
}
func (s *fakeStudioStore) SetStudioReplayCapability(_ context.Context, _ string, _ [32]byte, _ bool, _ int) error {
	return s.err()
}
func (s *fakeStudioStore) LeaveStudio(_ context.Context, _ string, digest [32]byte) error {
	s.digest = digest
	return s.err()
}
func (s *fakeStudioStore) err() error {
	if s.fail {
		return api.NewNotFound("Live session")
	}
	return nil
}

func TestStudioRouteBoundaries(t *testing.T) {
	const origin = "http://localhost:3001"
	store := &fakeStudioStore{}
	h := NewHandler(&application.Service{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	router := chi.NewRouter()
	h.RegisterStudioRoutes(router, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), authHTTP.ContextKeyUserID, "host")))
		})
	}, []string{origin}, store, false, nil)
	roomID := uuid.NewString()
	root := "/live-sessions"
	room := root + "/" + roomID
	guest := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{4}, 32))
	link := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{6}, 32))
	rotation := map[string]any{"expectedGeneration": 1, "linkSecret": link}
	create := map[string]any{"roomId": roomID, "canvasId": uuid.NewString(), "expectedRevision": 1,
		"linkSecret": link, "sealedSnapshot": base64.RawURLEncoding.EncodeToString(make([]byte, 29))}
	join := map[string]any{"displayName": "Guest", "linkSecret": link, "guestSecret": guest}
	request := func(method, path, authorization, selectedOrigin string, body any, expected int) {
		t.Helper()
		var raw []byte
		if value, ok := body.(json.RawMessage); ok {
			raw = value
		} else {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		// Each subcase exercises route behavior independent of the IP throttle.
		req.RemoteAddr = t.Name() + path + string(rune(expected)) + method + authorization + selectedOrigin
		req.Header.Set("Origin", selectedOrigin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", authorization)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != expected || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s returned %d (expected %d): %s", method, path, w.Code, expected, w.Body)
		}
		if strings.Contains(w.Body.String(), guest) || strings.Contains(w.Body.String(), link) {
			t.Fatal("room response reflected an admission secret")
		}
	}
	request("POST", root, "Bearer owner", origin, create, 201)
	if store.created.HostID != "host" || store.created.ID != roomID || len(store.created.Ciphertext) != 29 {
		t.Fatal("create did not use authenticated caller and sealed payload")
	}
	request("POST", root, "", origin, create, 401)
	request("POST", root, "Bearer owner", "", create, 403)
	request("POST", root, "Bearer owner", origin, json.RawMessage("{}"), 400)
	create["linkSecret"] = "bad"
	request("POST", root, "Bearer owner", origin, create, 400)
	request("POST", room+"/join", "", origin, join, 200)
	if store.joined.Name != "Guest" || store.joined.RoomID != roomID || store.joined.LinkDigest == store.joined.CredentialDigest {
		t.Fatal("join did not produce separate digests")
	}
	request("POST", room+"/join", "", origin, json.RawMessage("{"), 400)
	request("POST", room+"/join", "", origin, json.RawMessage(`{"displayName":"`+strings.Repeat("x", studioAdmissionBytes)+`"}`), 413)
	request("POST", room+"/join", "", "https://incorrect.test", join, 403)
	request("POST", room+"/join", "", origin, map[string]any{"linkSecret": link, "guestSecret": link, "displayName": "Guest"}, 400)
	request("POST", room+"/rotate-link", "Bearer owner", origin, rotation, 200)
	request("POST", room+"/rotate-link", "Bearer owner", origin, map[string]any{"expectedGeneration": 0, "linkSecret": link}, 400)
	request("POST", room+"/rotate-link", "Bearer owner", origin, json.RawMessage("{"), 400)
	request("POST", room+"/admission/resume", "Room "+guest, origin, nil, 200)
	digest, _ := domain.StudioSecretDigest(guest)
	if store.digest != digest {
		t.Fatal("credential was not reduced to a digest")
	}
	request("POST", room+"/admission/resume", "Bearer "+guest, origin, nil, 404)
	request("DELETE", room+"/admission", "Room "+guest, origin, nil, 204)
	request("DELETE", room+"/admission", "", origin, nil, 404)
	request("POST", room+"/participants", "Bearer owner", origin, nil, 200)
	request("POST", room+"/admission/status", "Room "+guest, origin, nil, 200)
	request("DELETE", room, "Bearer owner", origin, nil, 204)
	request("POST", root+"/invalid/participants", "Bearer owner", origin, nil, 404)
	request("DELETE", root+"/invalid", "Bearer owner", origin, nil, 404)
	store.fail = true
	create["linkSecret"] = link
	request("POST", root, "Bearer owner", origin, create, 404)
	request("POST", room+"/join", "", origin, join, 404)
	request("POST", room+"/rotate-link", "Bearer owner", origin, rotation, 404)
	request("POST", room+"/admission/resume", "Room "+guest, origin, nil, 404)
	request("DELETE", room+"/admission", "Room "+guest, origin, nil, 404)
	request("POST", room+"/participants", "Bearer owner", origin, nil, 404)
	request("DELETE", room, "Bearer owner", origin, nil, 404)

	disabled := chi.NewRouter()
	NewHandler(nil, h.logger).RegisterStudioRoutes(disabled, func(next http.Handler) http.Handler { return next }, []string{origin}, store, false, nil)
	w := httptest.NewRecorder()
	disabled.ServeHTTP(w, httptest.NewRequest("POST", room+"/join", nil))
	if w.Code != 404 {
		t.Fatalf("disabled canvas module exposed guest admission: %d", w.Code)
	}
}

func (s *fakeStudioStore) StudioGuests(_ context.Context, _ domain.StudioManager, _ string) ([]domain.StudioGuest, error) {
	return []domain.StudioGuest{}, s.err()
}

func (s *fakeStudioStore) AppendStudioUpdate(_ context.Context, _ string, _ [32]byte, _ string, _ []byte) error {
	return s.err()
}
func (s *fakeStudioStore) ReadStudioUpdates(_ context.Context, _ string, _ [32]byte, _ int) ([]domain.StudioUpdate, int, error) {
	return nil, 0, s.err()
}

func (s *fakeStudioStore) CreateStudioDraft(_ context.Context, cmd domain.StudioCreate) (domain.StudioRoom, error) {
	s.created = cmd
	return domain.StudioRoom{ID: cmd.ID, LinkGeneration: 1}, s.err()
}

func (s *fakeStudioStore) StudioAccountName(_ context.Context, _ string) (string, error) {
	return "Profile name", s.err()
}
