package interfaces

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/go-chi/chi/v5"
)

const studioRenewLead = 5 * time.Minute

type studioPeer struct {
	id        string
	wake      chan struct{}
	awareness chan studioWire
}

type studioRelay struct {
	store      StudioRepository
	mutex      sync.Mutex
	rooms      map[string]map[*studioPeer]struct{}
	handshakes chan struct{}
	sockets    int
}

func newStudioRelay(store StudioRepository) *studioRelay {
	return &studioRelay{store: store, rooms: make(map[string]map[*studioPeer]struct{}), handshakes: make(chan struct{}, 48)}
}

type studioWire struct {
	Type     string `json:"type"`
	After    int    `json:"after,omitempty"`
	Secret   string `json:"secret,omitempty"`
	ID       string `json:"id,omitempty"`
	Sequence int    `json:"sequence,omitempty"`
	Payload  string `json:"payload,omitempty"`
	Name     string `json:"name,omitempty"`
	Peer     string `json:"peer,omitempty"`
}

func (s *studioRelay) attach(room string, peer *studioPeer) bool {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	peers := s.rooms[room]
	if s.sockets >= 256 || len(peers) >= domain.StudioGuestsPerRoom {
		return false
	}
	for active := range peers {
		if active.id == peer.id {
			return false
		}
	}
	if peers == nil {
		peers = make(map[*studioPeer]struct{})
		s.rooms[room] = peers
	}
	peers[peer] = struct{}{}
	s.sockets++
	return true
}

func (s *studioRelay) remove(room string, peer *studioPeer) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	delete(s.rooms[room], peer)
	s.sockets--
	if len(s.rooms[room]) == 0 {
		delete(s.rooms, room)
	}
}

func (s *studioRelay) notify(room string, sender *studioPeer, event studioWire) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for peer := range s.rooms[room] {
		if event.Type == "update" {
			select {
			case peer.wake <- struct{}{}:
			default:
			}
		} else if peer != sender {
			select {
			case peer.awareness <- event:
			default:
			}
		}
	}
}

func parseStudioFrame(frame studioWire) ([]byte, bool) {
	var limit int
	switch frame.Type {
	case "update":
		if !studioRoomID(frame.ID) {
			return nil, false
		}
		limit = domain.StudioMaxUpdateBytes
	case "awareness":
		if frame.ID != "" {
			return nil, false
		}
		limit = domain.StudioMaxAwarenessBytes
	default:
		return nil, false
	}
	if frame.Secret != "" || frame.After != 0 || frame.Sequence != 0 || frame.Name != "" || frame.Peer != "" ||
		len(frame.Payload) < base64.RawURLEncoding.EncodedLen(29) ||
		len(frame.Payload) > base64.RawURLEncoding.EncodedLen(limit) {
		return nil, false
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(frame.Payload)
	return data, err == nil && len(data) >= 29 && len(data) <= limit
}

func (s *studioRelay) connect(w http.ResponseWriter, r *http.Request) {
	room := chi.URLParam(r, "room")
	if !studioRoomID(room) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	select {
	case s.handshakes <- struct{}{}:
	default:
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	handshaking := true
	defer func() {
		if handshaking {
			<-s.handshakes
		}
	}()
	// Origin was checked against the exact configured allowlist before upgrade.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{r.Header.Get("Origin")}})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(2048)
	handshake, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 4*time.Second)
	defer stop()
	var hello studioWire
	err = wsjson.Read(handshake, conn, &hello)
	digest, valid := domain.StudioSecretDigest(hello.Secret)
	if err != nil || !valid || hello.Type != "join" || hello.After < 0 || hello.After > domain.StudioMaxSequence {
		conn.Close(websocket.StatusPolicyViolation, "Room admission required")
		return
	}
	view, err := s.store.ResumeStudio(handshake, room, digest, false)
	if err != nil {
		conn.Close(studioSocketCode(err), "Room admission unavailable")
		return
	}
	peer := &studioPeer{id: view.Guest.ID, wake: make(chan struct{}, 1), awareness: make(chan studioWire, 12)}
	if !s.attach(room, peer) {
		conn.Close(websocket.StatusTryAgainLater, "Room is busy")
		return
	}
	handshaking = false
	<-s.handshakes
	defer func() {
		s.remove(room, peer)
		s.notify(room, peer, studioWire{Type: "leave", Peer: peer.id})
	}()
	conn.SetReadLimit(180_000)
	s.serve(context.WithoutCancel(r.Context()), conn, room, digest, view.Guest, peer, hello.After)
}

func studioSocketCode(err error) websocket.StatusCode {
	if errors.Is(err, domain.ErrStudioReplayPosition) {
		return 4010
	}
	var failure *api.AppError
	if errors.As(err, &failure) {
		switch failure.HTTPStatus {
		case 404:
			return websocket.StatusPolicyViolation
		case 429:
			return 4009
		case 409:
			return websocket.StatusPolicyViolation
		}
	}
	return websocket.StatusInternalError
}

func (s *studioRelay) serve(parent context.Context, conn *websocket.Conn, room string, digest [32]byte, guest domain.StudioGuest, peer *studioPeer, after int) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	acks := make(chan string, 16)
	failure := make(chan websocket.StatusCode, 1)
	go s.receive(ctx, conn, room, digest, guest, peer, acks, failure)
	write := func(frame studioWire) error {
		deadline, stop := context.WithTimeout(ctx, 4*time.Second)
		defer stop()
		return wsjson.Write(deadline, conn, frame)
	}
	pull := func() error {
		for {
			query, stop := context.WithTimeout(ctx, 3*time.Second)
			changes, latest, err := s.store.ReadStudioUpdates(query, room, digest, after)
			stop()
			if err != nil {
				return err
			}
			if after > latest {
				return api.NewConflict("Invalid room update position")
			}
			for _, change := range changes {
				if err := write(studioWire{Type: "update", ID: change.ID, Sequence: change.Sequence, Payload: base64.RawURLEncoding.EncodeToString(change.Ciphertext)}); err != nil {
					return err
				}
				after = change.Sequence
			}
			if after >= latest {
				return nil
			}
		}
	}
	if err := pull(); err != nil {
		conn.Close(studioSocketCode(err), "Room updates unavailable")
		return
	}
	if write(studioWire{Type: "ready", Peer: guest.ID}) != nil {
		return
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	expires := guest.ExpiresAt
	renewAt := expires.Add(-studioRenewLead)
	for {
		var frame studioWire
		select {
		case <-ctx.Done():
			return
		case code := <-failure:
			if code != websocket.StatusNormalClosure {
				conn.Close(code, "Room connection closed")
			}
			return
		case id := <-acks:
			frame = studioWire{Type: "ack", ID: id}
		case frame = <-peer.awareness:
		case <-peer.wake:
		case <-ticker.C:
		}
		now := time.Now()
		if !now.Before(renewAt) && now.Before(expires) {
			// Browsers automatically answer WebSocket pings even while idle.
			// A half-open connection must not keep its admission alive.
			probe, stop := context.WithTimeout(ctx, 3*time.Second)
			err := conn.Ping(probe)
			stop()
			if err != nil {
				return
			}
			refresh, stop := context.WithTimeout(ctx, 3*time.Second)
			renewed, err := s.store.RenewStudioAdmission(refresh, room, digest)
			stop()
			if err != nil {
				conn.Close(studioSocketCode(err), "Room admission unavailable")
				return
			}
			renewAt = renewed.Add(-studioRenewLead)
			if !renewed.After(expires) {
				// The room's own expiry caps renewal. No more pings are needed.
				renewAt = renewed
			}
			expires = renewed
		}
		if !time.Now().Before(expires) {
			// A second backend may already have renewed this same grant.
			check, stop := context.WithTimeout(ctx, 3*time.Second)
			view, err := s.store.ResumeStudio(check, room, digest, false)
			stop()
			if err != nil || !view.Guest.ExpiresAt.After(time.Now()) {
				if err == nil {
					err = api.NewNotFound("Live session")
				}
				conn.Close(studioSocketCode(err), "Room admission unavailable")
				return
			}
			expires = view.Guest.ExpiresAt
			renewAt = expires.Add(-studioRenewLead)
		}
		if frame.Type == "awareness" || frame.Type == "leave" {
			// Recheck the recipient without re-reading durable history per cursor packet.
			check, stop := context.WithTimeout(ctx, 2*time.Second)
			_, err := s.store.ResumeStudio(check, room, digest, false)
			stop()
			if err != nil {
				conn.Close(studioSocketCode(err), "Room admission unavailable")
				return
			}
		} else if err := pull(); err != nil {
			conn.Close(studioSocketCode(err), "Room updates unavailable")
			return
		}
		if frame.Type != "" && write(frame) != nil {
			return
		}
	}
}

func (s *studioRelay) receive(ctx context.Context, conn *websocket.Conn, room string, digest [32]byte, guest domain.StudioGuest, peer *studioPeer, acks chan<- string, failure chan<- websocket.StatusCode) {
	code := websocket.StatusNormalClosure
	defer func() { failure <- code }()
	var window time.Time
	count := 0
	for {
		var frame studioWire
		if err := wsjson.Read(ctx, conn, &frame); err != nil {
			return
		}
		now := time.Now()
		if now.Sub(window) >= time.Second {
			window = now
			count = 0
		}
		count++
		ciphertext, valid := parseStudioFrame(frame)
		if !valid || count > 24 {
			code = websocket.StatusPolicyViolation
			return
		}
		check, stop := context.WithTimeout(ctx, 3*time.Second)
		var err error
		if frame.Type == "update" {
			err = s.store.AppendStudioUpdate(check, room, digest, frame.ID, ciphertext)
		} else {
			_, err = s.store.ResumeStudio(check, room, digest, false)
		}
		stop()
		if err != nil {
			code = studioSocketCode(err)
			return
		}
		if frame.Type == "update" {
			s.notify(room, peer, studioWire{Type: "update"})
			select {
			case acks <- frame.ID:
			case <-ctx.Done():
				return
			}
		} else {
			s.notify(room, peer, studioWire{Type: "awareness", Payload: frame.Payload, Peer: guest.ID, Name: guest.Name})
		}
	}
}
