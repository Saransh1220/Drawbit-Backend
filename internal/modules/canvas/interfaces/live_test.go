package interfaces

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/drawbit/backend/internal/modules/canvas/application"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func TestLiveTicketScopeExpiryAndReuse(t *testing.T) {
	hub := newLiveHub(nil)
	scope := liveScope{uuid.NewString(), uuid.NewString()}
	other := liveScope{scope.workspace, uuid.NewString()}
	now := time.Now()
	token := hub.issue(scope, "owner", now, now.Add(time.Minute))
	if _, ok := hub.take(token, other, now); ok {
		t.Fatal("accepted the ticket for a different canvas")
	}
	if ticket, ok := hub.take(token, scope, now); !ok || ticket.actor != "owner" {
		t.Fatal("lost the original scope or identity")
	}
	if _, ok := hub.take(token, scope, now); ok {
		t.Fatal("accepted a reused ticket")
	}
	expiring := hub.issue(scope, "owner", now, now.Add(time.Minute))
	if _, ok := hub.take(expiring, scope, now.Add(liveTicketTTL)); ok {
		t.Fatal("accepted an expired ticket")
	}
	if token := hub.issue(scope, "owner", now, now); token != "" {
		t.Fatal("issued a ticket for an expired session")
	}
}

func TestLivePoseBoundsAndIdentity(t *testing.T) {
	shape := liveShape{ID: "element", Type: "freedraw", StrokeColor: "#aaBBcc", StrokeWidth: 3, Points: []livePoint{{X: 4, Y: -5}}}
	if !(liveEvent{Type: "pose", Shapes: []liveShape{shape}}).validPose() {
		t.Fatal("rejected normal stroke")
	}
	for _, event := range []liveEvent{
		{Type: "revision", Revision: 4},
		{Type: "pose", Name: "other user"},
		{Type: "pose", Cursor: &livePoint{X: 100_000_000}},
		{Type: "pose", Shapes: []liveShape{{ID: "bad", Type: "invalid"}}},
		{Type: "pose", Shapes: make([]liveShape, 33)},
		{Type: "pose", Shapes: []liveShape{{ID: "bad", Type: "line", StrokeWidth: 2, StrokeColor: "red red"}}},
		{Type: "pose", Shapes: []liveShape{{ID: "bad", Type: "freedraw", StrokeWidth: 2, StrokeColor: "#aabbcc", Points: make([]livePoint, 1601)}}},
		{Type: "pose", Shapes: []liveShape{{ID: "bad", Type: "freedraw", StrokeWidth: 2, StrokeColor: "#aabbcc", Points: []livePoint{{Y: 1e9}}}}},
	} {
		if event.validPose() {
			t.Fatalf("accepted invalid pose of type %q", event.Type)
		}
	}
}

func TestLiveConnectionsDeliverPosesAndRecheckPermissions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	var revoked atomic.Bool
	var revision atomic.Int64
	revision.Store(1)
	scope := liveScope{uuid.NewString(), uuid.NewString()}
	other := liveScope{scope.workspace, uuid.NewString()}
	access := func(_ context.Context, actor, _, _ string) (int64, string, error) {
		if actor == "member" && revoked.Load() {
			return 0, "", api.NewNotFound("Canvas")
		}
		return revision.Load(), actor, nil
	}
	handler := &Handler{service: &application.Service{}, live: newLiveHub(access)}
	router := chi.NewRouter()
	const origin = "http://localhost:3001"
	router.Get("/{workspace}/{id}", handler.liveConnect([]string{origin}))
	server := httptest.NewServer(router)
	defer server.Close()

	connect := func(room liveScope, selectedOrigin string) (*websocket.Conn, *http.Response, error) {
		t.Helper()
		return websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/"+room.workspace+"/"+room.canvas,
			&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {selectedOrigin}}})
	}
	join := func(room liveScope, actor string) *websocket.Conn {
		t.Helper()
		conn, _, err := connect(room, origin)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.CloseNow() })
		now := time.Now()
		token := handler.live.issue(room, actor, now, now.Add(time.Minute))
		if err := wsjson.Write(ctx, conn, map[string]string{"ticket": token}); err != nil {
			t.Fatal(err)
		}
		var ready liveEvent
		if err := wsjson.Read(ctx, conn, &ready); err != nil || ready.Type != "ready" || ready.Revision != 1 {
			t.Fatalf("ready = %+v, err = %v", ready, err)
		}
		return conn
	}
	if conn, resp, err := connect(scope, "http://localhost:3002"); err == nil || resp == nil || resp.StatusCode != 403 {
		if conn != nil {
			conn.CloseNow()
		}
		t.Fatalf("different origin was allowed: %v", err)
	}
	ownerConn := join(scope, "owner")
	memberConn := join(scope, "member")
	otherConn := join(other, "outsider")
	pose := liveEvent{Type: "pose", Cursor: &livePoint{X: 12, Y: 34}}
	if err := wsjson.Write(ctx, ownerConn, pose); err != nil {
		t.Fatal(err)
	}
	var event liveEvent
	if err := wsjson.Read(ctx, memberConn, &event); err != nil ||
		event.Type != "pose" || event.Name != "owner" || event.Peer == "" || event.Cursor == nil || *event.Cursor != *pose.Cursor {
		t.Fatalf("live pose = %+v, err = %v", event, err)
	}
	// A revision event still reaches an isolated room only when it is
	// announced to that room or picked up by its own revision check.
	revision.Store(2)
	handler.live.publish(scope, nil, liveEvent{Type: "changed"})
	if err := wsjson.Read(ctx, memberConn, &event); err != nil || event.Type != "revision" || event.Revision != 2 {
		t.Fatalf("revision event = %+v, err = %v", event, err)
	}
	timed, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	if _, _, err := otherConn.Read(timed); err == nil {
		t.Fatal("a different room received a scoped notification")
	}
	stop()
	revoked.Store(true)
	handler.live.publish(scope, nil, liveEvent{Type: "changed"})
	if _, _, err := memberConn.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("revoked member remained connected: %v", err)
	}
}
