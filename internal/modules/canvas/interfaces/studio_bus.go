package interfaces

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const studioChannelPrefix = "drawbit:studio:v1:"
const studioBusMaxBytes = 68 * 1024
const studioBusLifetime = 5 * time.Second

type studioBusEvent struct {
	Node string     `json:"node"`
	Sent int64      `json:"sent"`
	Wire studioWire `json:"wire"`
}

type studioBusPacket struct {
	channel string
	event   studioBusEvent
}

// StudioBus carries short-lived room events. PostgreSQL remains authoritative
// for admissions and the durable log.
type StudioBus struct {
	ctx    context.Context
	client *redis.Client
	key    []byte
	node   string
	out    chan studioBusPacket
}

func NewStudioBus(ctx context.Context, client *redis.Client, secret string) *StudioBus {
	derive := hmac.New(sha256.New, []byte(secret))
	derive.Write([]byte("drawbit:studio:redis-relay:v1"))
	bus := &StudioBus{ctx: ctx, client: client, key: derive.Sum(nil), node: uuid.NewString(), out: make(chan studioBusPacket, 128)}
	go bus.run()
	return bus
}

func (b *StudioBus) send(room string, wire studioWire) {
	packet := studioBusPacket{channel: studioChannelPrefix + room, event: studioBusEvent{
		Node: b.node, Sent: time.Now().UnixMilli(), Wire: wire,
	}}
	select {
	case b.out <- packet:
	case <-b.ctx.Done():
	default:
		// Next presence heartbeat or durable database poll is sufficient.
	}
}

func (b *StudioBus) run() {
	for {
		select {
		case <-b.ctx.Done():
			return
		case packet := <-b.out:
			if !studioBusFresh(packet.event.Sent, time.Now()) {
				continue
			}
			payload, err := json.Marshal(packet.event)
			if err != nil {
				continue
			}
			msg := base64.RawURLEncoding.EncodeToString(b.sign(packet.channel, payload)) + "." + string(payload)
			ctx, cancel := context.WithTimeout(b.ctx, 250*time.Millisecond)
			_ = b.client.Publish(ctx, packet.channel, msg).Err()
			cancel()
		}
	}
}

func (b *StudioBus) subscribe(ctx context.Context, room string, receive func(studioWire)) {
	channel := studioChannelPrefix + room
	subscription := b.client.Subscribe(ctx, channel)
	defer subscription.Close()
	events := subscription.Channel(redis.WithChannelSize(8), redis.WithChannelSendTimeout(50*time.Millisecond))
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				return
			}
			if event.Channel == channel {
				if wire, ok := b.open(channel, event.Payload, time.Now()); ok {
					receive(wire)
				}
			}
		}
	}
}

func (b *StudioBus) sign(channel string, payload []byte) []byte {
	mac := hmac.New(sha256.New, b.key)
	mac.Write([]byte(channel))
	mac.Write([]byte{0})
	mac.Write(payload)
	return mac.Sum(nil)
}

func (b *StudioBus) open(channel, message string, now time.Time) (studioWire, bool) {
	if len(message) > studioBusMaxBytes {
		return studioWire{}, false
	}
	tag, body, ok := strings.Cut(message, ".")
	if !ok || len(tag) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
		return studioWire{}, false
	}
	actual, err := base64.RawURLEncoding.Strict().DecodeString(tag)
	if err != nil || !hmac.Equal(actual, b.sign(channel, []byte(body))) {
		return studioWire{}, false
	}
	var event studioBusEvent
	if err = json.Unmarshal([]byte(body), &event); err != nil || !studioRoomID(event.Node) ||
		event.Node == b.node || !studioBusFresh(event.Sent, now) {
		return studioWire{}, false
	}
	return event.Wire, studioBusWire(event.Wire)
}

func studioBusFresh(sent int64, now time.Time) bool {
	return sent >= now.Add(-studioBusLifetime).UnixMilli() && sent <= now.Add(time.Second).UnixMilli()
}

func studioBusWire(wire studioWire) bool {
	if wire.Secret != "" || wire.ID != "" || wire.After != 0 || wire.Sequence != 0 || wire.Recovery {
		return false
	}
	switch wire.Type {
	case "update":
		return wire.Peer == "" && wire.Payload == "" && wire.Name == "" && wire.Connection == "" && wire.Presence == ""
	case "leave":
		return studioRoomID(wire.Peer) && studioRoomID(wire.Connection) &&
			wire.Payload == "" && wire.Name == "" && wire.Presence == ""
	case "awareness":
		_, nameOK := domain.StudioDisplayName(wire.Name)
		presence, err := uuid.Parse(wire.Presence)
		validPresence := err == nil && presence.String() == wire.Presence && (presence.Version() == 4 || presence.Version() == 5)
		if !studioRoomID(wire.Peer) || !studioRoomID(wire.Connection) || !validPresence || !nameOK {
			return false
		}
		_, ok := parseStudioFrame(studioWire{Type: wire.Type, Payload: wire.Payload})
		return ok
	default:
		return false
	}
}
