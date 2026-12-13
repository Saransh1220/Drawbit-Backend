package interfaces

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type socketTestStore struct {
	fakeStudioStore
	mu      sync.Mutex
	people  map[[32]byte]domain.StudioGuest
	updates []domain.StudioUpdate
	floor   int
	renewed chan [32]byte
}

func (s *socketTestStore) RenewStudioAdmission(_ context.Context, _ string, digest [32]byte) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	viewer, ok := s.people[digest]
	if !ok || !viewer.ExpiresAt.After(time.Now()) {
		return time.Time{}, api.NewNotFound("Live session")
	}
	viewer.ExpiresAt = time.Now().Add(15 * time.Minute)
	s.people[digest] = viewer
	if s.renewed != nil {
		s.renewed <- digest
	}
	return viewer.ExpiresAt, nil
}

func (s *socketTestStore) ResumeStudio(_ context.Context, room string, digest [32]byte, _ bool) (domain.StudioGuestView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if viewer, ok := s.people[digest]; ok {
		return domain.StudioGuestView{RoomID: room, Guest: viewer}, nil
	}
	return domain.StudioGuestView{}, api.NewNotFound("Live session")
}

func (s *socketTestStore) AppendStudioUpdate(_ context.Context, _ string, digest [32]byte, id string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.people[digest]; !ok {
		return api.NewNotFound("Live session")
	}
	s.updates = append(s.updates, domain.StudioUpdate{ID: id, Ciphertext: data, Sequence: len(s.updates) + 1})
	return nil
}
func (s *socketTestStore) ReadStudioUpdates(_ context.Context, _ string, digest [32]byte, after int) ([]domain.StudioUpdate, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.people[digest]; !ok {
		return nil, 0, api.NewNotFound("Live session")
	}
	if after > len(s.updates) {
		return nil, len(s.updates), nil
	}
	if after < s.floor {
		return nil, len(s.updates), domain.ErrStudioReplayPosition
	}
	return append([]domain.StudioUpdate(nil), s.updates[after:]...), len(s.updates), nil
}

func TestStudioSocketChecksScopeAndRelaysOpaqueFrames(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 9*time.Second)
	defer cancel()
	store := &socketTestStore{people: make(map[[32]byte]domain.StudioGuest)}
	secret := func(raw string) string {
		encoded := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat(raw, 32)))
		digest, _ := domain.StudioSecretDigest(encoded)
		store.people[digest] = domain.StudioGuest{ID: uuid.NewString(), Name: raw, ExpiresAt: time.Now().Add(15 * time.Minute)}
		return encoded
	}
	first, second, lagging := secret("a"), secret("b"), secret("d")
	relay := newStudioRelay(store)
	router := chi.NewRouter()
	const origin = "http://localhost:3001"
	router.With(studioOrigin([]string{origin})).Get("/{room}", relay.connect)
	server := httptest.NewServer(router)
	defer server.Close()
	room := uuid.NewString()
	dial := func(origin string) (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/"+room, &websocket.DialOptions{
			HTTPHeader: http.Header{"Origin": []string{origin}},
		})
	}
	connect := func(credential string, after int) *websocket.Conn {
		t.Helper()
		conn, _, err := dial(origin)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.CloseNow() })
		if err := wsjson.Write(ctx, conn, studioWire{Type: "join", Secret: credential, After: after}); err != nil {
			t.Fatal(err)
		}
		return conn
	}
	read := func(conn *websocket.Conn, kind string) studioWire {
		t.Helper()
		var wire studioWire
		if err := wsjson.Read(ctx, conn, &wire); err != nil || wire.Type != kind {
			t.Fatalf("want %s, got %+v, %v", kind, wire, err)
		}
		return wire
	}
	if _, res, err := dial("http://localhost:3002"); err == nil || res == nil || res.StatusCode != 403 {
		t.Fatalf("other origin: %v", err)
	}
	invalid := connect("wrong", 0)
	if _, _, err := invalid.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("no credential: %v", err)
	}
	a, b := connect(first, 0), connect(second, 0)
	aReady, bReady := read(a, "ready"), read(b, "ready")
	if aReady.Peer == bReady.Peer || aReady.Peer == "" {
		t.Fatal("guest identity mixed")
	}
	payload := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("c", 29)))
	if err := wsjson.Write(ctx, a, studioWire{Type: "awareness", Payload: payload}); err != nil {
		t.Fatal(err)
	}
	pose := read(b, "awareness")
	if pose.Peer != aReady.Peer || pose.Name != "a" || pose.Payload != payload {
		t.Fatal("awareness attributes were not server scoped")
	}
	update := studioWire{Type: "update", ID: uuid.NewString(), Payload: payload}
	if err := wsjson.Write(ctx, a, update); err != nil {
		t.Fatal(err)
	}
	if out := read(a, "update"); out.Sequence != 1 || out.ID != update.ID || out.Payload != payload {
		t.Fatal("update did not replay exactly")
	}
	read(a, "ack")
	read(b, "update")
	b.CloseNow()
	departed := read(a, "leave")
	if departed.Peer != bReady.Peer {
		t.Fatal("wrong departure")
	}
	rejoined := connect(second, 0)
	if replay := read(rejoined, "update"); replay.ID != update.ID {
		t.Fatal("late join missed edit")
	}
	read(rejoined, "ready")
	if err := wsjson.Write(ctx, rejoined, studioWire{Type: "awareness", Payload: payload, Name: "forged"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := rejoined.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("bad frame: %v", err)
	}
	read(a, "leave")
	store.mu.Lock()
	store.floor = 1
	store.mu.Unlock()
	stale := connect(lagging, 0)
	if _, _, err := stale.Read(ctx); websocket.CloseStatus(err) != 4010 {
		t.Fatalf("stale cursor did not request checkpoint recovery: %v", err)
	}
	read(a, "leave")
	recovered := connect(lagging, 1)
	read(recovered, "ready")
	digest, _ := domain.StudioSecretDigest(first)
	store.mu.Lock()
	delete(store.people, digest)
	store.mu.Unlock()
	if _, _, err := a.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("revoked socket: %v", err)
	}
}

func TestStudioSocketRenewsIdleParticipant(t *testing.T) {
	const origin = "http://localhost:3001"
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	secret := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("r", 32)))
	digest, _ := domain.StudioSecretDigest(secret)
	guest := domain.StudioGuest{ID: uuid.NewString(), ExpiresAt: time.Now().Add(time.Minute)}
	store := &socketTestStore{
		people:  map[[32]byte]domain.StudioGuest{digest: guest},
		renewed: make(chan [32]byte, 1),
	}
	relay := newStudioRelay(store)
	router := chi.NewRouter()
	router.With(studioOrigin([]string{origin})).Get("/{room}", relay.connect)
	server := httptest.NewServer(router)
	defer server.Close()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/"+uuid.NewString(),
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": []string{origin}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err := wsjson.Write(ctx, conn, studioWire{Type: "join", Secret: secret}); err != nil {
		t.Fatal(err)
	}
	var ready studioWire
	if err := wsjson.Read(ctx, conn, &ready); err != nil || ready.Type != "ready" {
		t.Fatalf("idle guest never joined: %s (%v)", ready.Type, err)
	}
	// Process control frames without sending any edits or presence messages.
	idle := conn.CloseRead(ctx)
	select {
	case renewed := <-store.renewed:
		if renewed != digest {
			t.Fatal("renewed a different participant")
		}
	case <-idle.Done():
		t.Fatal("idle participant's socket closed without renewing")
	}
}
