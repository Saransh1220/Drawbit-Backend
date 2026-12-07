package interfaces

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/drawbit/backend/internal/gateway/middleware"
	"github.com/drawbit/backend/internal/modules/canvas/application"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const (
	liveTicketTTL      = 20 * time.Second
	liveLease          = 10 * time.Minute
	liveMaxTickets     = 512
	liveMaxPeers       = 16
	liveMaxConnections = 512
	liveMaxMessage     = 64 * 1024
)

type liveScope struct{ workspace, canvas string }

type LiveCanvasAccess func(ctx context.Context, actor, workspace, canvas string) (revision int64, name string, err error)

type liveTicket struct {
	scope                liveScope
	actor                string
	expires, sessionEnds time.Time
}

type livePeer struct {
	id     string
	events chan liveEvent
	stop   context.CancelFunc
}

type liveHub struct {
	mu          sync.Mutex
	tickets     map[string]liveTicket
	rooms       map[liveScope]map[*livePeer]struct{}
	connections int
	handshakes  chan struct{}
	access      LiveCanvasAccess
}

func newLiveHub(access LiveCanvasAccess) *liveHub {
	return &liveHub{tickets: make(map[string]liveTicket), rooms: make(map[liveScope]map[*livePeer]struct{}), access: access, handshakes: make(chan struct{}, 64)}
}

func (h *liveHub) issue(scope liveScope, actor string, now, sessionEnds time.Time) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for token, item := range h.tickets {
		if !item.expires.After(now) {
			delete(h.tickets, token)
		}
	}
	if len(h.tickets) >= liveMaxTickets || !sessionEnds.After(now) {
		return ""
	}
	token := uuid.NewString()
	h.tickets[token] = liveTicket{scope, actor, now.Add(liveTicketTTL), sessionEnds}
	return token
}

func (h *liveHub) take(token string, scope liveScope, now time.Time) (liveTicket, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	item, ok := h.tickets[token]
	if !ok || item.scope != scope {
		return liveTicket{}, false
	}
	delete(h.tickets, token)
	return item, item.expires.After(now) && item.sessionEnds.After(now)
}

func (h *liveHub) join(scope liveScope, p *livePeer) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	room := h.rooms[scope]
	if len(room) >= liveMaxPeers || h.connections >= liveMaxConnections {
		return false
	}
	if room == nil {
		room = make(map[*livePeer]struct{})
		h.rooms[scope] = room
	}
	room[p] = struct{}{}
	h.connections++
	return true
}

func (h *liveHub) leave(scope liveScope, p *livePeer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	room := h.rooms[scope]
	delete(room, p)
	h.connections--
	if len(room) == 0 {
		delete(h.rooms, scope)
	}
}

func (h *liveHub) publish(scope liveScope, except *livePeer, event liveEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for p := range h.rooms[scope] {
		if p == except {
			continue
		}
		select {
		case p.events <- event:
		default:
			p.stop()
		}
	}
}

type livePoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type liveShape struct {
	ID          string      `json:"id"`
	Type        string      `json:"type"`
	X1          float64     `json:"x1"`
	Y1          float64     `json:"y1"`
	X2          float64     `json:"x2"`
	Y2          float64     `json:"y2"`
	Rotation    float64     `json:"rotation,omitempty"`
	StrokeColor string      `json:"strokeColor"`
	StrokeWidth float64     `json:"strokeWidth"`
	Points      []livePoint `json:"points,omitempty"`
}

type liveEvent struct {
	Type     string      `json:"type"`
	Peer     string      `json:"peer,omitempty"`
	Name     string      `json:"name,omitempty"`
	Revision int64       `json:"revision,omitempty"`
	Cursor   *livePoint  `json:"cursor,omitempty"`
	Shapes   []liveShape `json:"shapes,omitempty"`
}

func liveCoordinates(values ...float64) bool {
	for _, v := range values {
		if math.IsNaN(v) || math.Abs(v) > 10_000_000 {
			return false
		}
	}
	return true
}

func validLiveColor(color string) bool {
	if len(color) != 7 || color[0] != '#' {
		return false
	}
	for _, char := range color[1:] {
		if !(char >= '0' && char <= '9' || char >= 'a' && char <= 'f' || char >= 'A' && char <= 'F') {
			return false
		}
	}
	return true
}

func (e liveEvent) validPose() bool {
	if e.Type != "pose" || len(e.Shapes) > 32 || e.Peer != "" || e.Name != "" || e.Revision != 0 {
		return false
	}
	if e.Cursor != nil && !liveCoordinates(e.Cursor.X, e.Cursor.Y) {
		return false
	}
	pointCount := 0
	for _, shape := range e.Shapes {
		if !slices.Contains([]string{"rectangle", "diamond", "ellipse", "line", "arrow", "freedraw", "circle", "doublecircle", "frame", "text", "note", "icon", "stadium", "subroutine", "cylinder", "hexagon", "parallelogram", "parallelogram_alt", "trapezoid", "trapezoid_alt", "asymmetric"}, shape.Type) ||
			len(shape.ID) == 0 || len(shape.ID) > 128 || !validLiveColor(shape.StrokeColor) ||
			shape.StrokeWidth <= 0 || shape.StrokeWidth > 100 ||
			!liveCoordinates(shape.X1, shape.Y1, shape.X2, shape.Y2, shape.Rotation) {
			return false
		}
		pointCount += len(shape.Points)
		if pointCount > 1600 {
			return false
		}
		for _, point := range shape.Points {
			if !liveCoordinates(point.X, point.Y) {
				return false
			}
		}
	}
	return true
}

func requestLiveScope(r *http.Request) liveScope {
	return liveScope{chi.URLParam(r, "workspace"), chi.URLParam(r, "id")}
}

func (h *Handler) issueLiveTicket(w http.ResponseWriter, r *http.Request) {
	scope := requestLiveScope(r)
	if _, _, err := h.live.access(r.Context(), owner(r), scope.workspace, scope.canvas); err != nil {
		h.failure(w, r, "live_ticket", err)
		return
	}
	now := time.Now()
	expires := middleware.AccessTokenExpiresAt(r.Context())
	token := h.live.issue(scope, owner(r), now, expires)
	if token == "" {
		response.Error(w, &api.AppError{Code: "LIVE_BUSY", Message: "Live collaboration is temporarily unavailable", HTTPStatus: http.StatusServiceUnavailable})
		return
	}
	response.OK(w, map[string]string{"ticket": token})
}

func (h *Handler) liveConnect(origins []string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		origin := r.Header.Get("Origin")
		if origin == "" || !slices.Contains(origins, origin) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		scope := requestLiveScope(r)
		if !application.UUID(scope.workspace) || !application.UUID(scope.canvas) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if h.service == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		select {
		case h.live.handshakes <- struct{}{}:
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		checking := true
		defer func() {
			if checking {
				<-h.live.handshakes
			}
		}()
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{origin}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		conn.SetReadLimit(2048)
		var hello struct {
			Ticket string `json:"ticket"`
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		err = wsjson.Read(ctx, conn, &hello)
		cancel()
		if err != nil || !application.UUID(hello.Ticket) {
			conn.Close(websocket.StatusPolicyViolation, "Live session required")
			return
		}
		ticket, ok := h.live.take(hello.Ticket, scope, time.Now())
		if !ok {
			conn.Close(websocket.StatusPolicyViolation, "Live session expired")
			return
		}
		checking = false
		<-h.live.handshakes
		conn.SetReadLimit(liveMaxMessage)
		h.live.serve(conn, ticket)
	}
}

func (h *liveHub) serve(conn *websocket.Conn, ticket liveTicket) {
	deadline := time.Now().Add(liveLease)
	if ticket.sessionEnds.Before(deadline) {
		deadline = ticket.sessionEnds
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	checkedAccess := func() (int64, string, error) {
		check, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		return h.access(check, ticket.actor, ticket.scope.workspace, ticket.scope.canvas)
	}
	revision, name, err := checkedAccess()
	if err != nil {
		conn.Close(websocket.StatusPolicyViolation, "Live canvas is unavailable")
		return
	}
	peer := &livePeer{id: uuid.NewString(), events: make(chan liveEvent, 8), stop: cancel}
	if !h.join(ticket.scope, peer) {
		conn.Close(websocket.StatusTryAgainLater, "Live canvas is busy")
		return
	}
	defer func() {
		h.leave(ticket.scope, peer)
		h.publish(ticket.scope, nil, liveEvent{Type: "leave", Peer: peer.id})
	}()
	write := func(event liveEvent) error {
		send, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		return wsjson.Write(send, conn, event)
	}
	if write(liveEvent{Type: "ready", Revision: revision}) != nil {
		return
	}
	go func() {
		defer cancel()
		var lastPose time.Time
		var rapidMessages int
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			now := time.Now()
			if now.Sub(lastPose) < 55*time.Millisecond {
				rapidMessages++
				if rapidMessages >= 8 {
					conn.Close(websocket.StatusPolicyViolation, "Live message rate exceeded")
					return
				}
				continue
			}
			rapidMessages = 0
			lastPose = now
			var event liveEvent
			if kind != websocket.MessageText || json.Unmarshal(data, &event) != nil || !event.validPose() {
				conn.Close(websocket.StatusPolicyViolation, "Invalid live message")
				return
			}
			if _, _, err := checkedAccess(); err != nil {
				conn.Close(websocket.StatusPolicyViolation, "Live canvas is unavailable")
				return
			}
			event.Peer, event.Name = peer.id, name
			h.publish(ticket.scope, peer, event)
		}
	}()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		var event liveEvent
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case event = <-peer.events:
		}
		current, _, err := checkedAccess()
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				conn.Close(websocket.StatusPolicyViolation, "Live canvas is unavailable")
			}
			return
		}
		if current > revision || event.Type == "" {
			revision = current
			if write(liveEvent{Type: "revision", Revision: revision}) != nil {
				return
			}
		}
		if (event.Type == "pose" || event.Type == "leave") && write(event) != nil {
			return
		}
	}
}
