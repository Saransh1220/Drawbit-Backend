package interfaces

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestStudioBusChecksRoomFreshnessAndFrameKinds(t *testing.T) {
	now := time.Now()
	room := studioChannelPrefix + uuid.NewString()
	source := &StudioBus{key: []byte("unit test shared relay key"), node: uuid.NewString()}
	target := &StudioBus{key: source.key, node: uuid.NewString()}
	wrongKey := &StudioBus{key: []byte("different deployment key"), node: uuid.NewString()}
	pose := studioWire{Type: "awareness", Name: "Guest", Peer: uuid.NewString(), Presence: uuid.NewString(),
		Connection: uuid.NewString(), Payload: base64.RawURLEncoding.EncodeToString(make([]byte, 29))}
	encode := func(event studioBusEvent) string {
		data, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(source.sign(room, data)) + "." + string(data)
	}
	signed := encode(studioBusEvent{Node: source.node, Sent: now.UnixMilli(), Wire: pose})
	if got, ok := target.open(room, signed, now); !ok || got != pose {
		t.Fatalf("valid event was rejected: %+v", got)
	}
	if _, ok := source.open(room, signed, now); ok {
		t.Fatal("the publishing process accepted its own echo")
	}
	if _, ok := wrongKey.open(room, signed, now); ok {
		t.Fatal("a different deployment authenticated the message")
	}
	reject := []struct {
		label, channel, message string
	}{
		{"cross-room", studioChannelPrefix + uuid.NewString(), signed},
		{"tampered identity", room, strings.Replace(signed, "Guest", "Admin", 1)},
		{"oversized", room, strings.Repeat("a", studioBusMaxBytes+1)},
		{"malformed", room, "invalid"},
		{"expired", room, encode(studioBusEvent{Node: source.node, Sent: now.Add(-6 * time.Second).UnixMilli(), Wire: pose})},
		{"future", room, encode(studioBusEvent{Node: source.node, Sent: now.Add(2 * time.Second).UnixMilli(), Wire: pose})},
		{"credential", room, encode(studioBusEvent{Node: source.node, Sent: now.UnixMilli(), Wire: studioWire{Type: "update", Secret: "unexpected"}})},
		{"durable payload", room, encode(studioBusEvent{Node: source.node, Sent: now.UnixMilli(), Wire: studioWire{Type: "update", Payload: pose.Payload}})},
		{"unsupported message", room, encode(studioBusEvent{Node: source.node, Sent: now.UnixMilli(), Wire: studioWire{Type: "ready"}})},
	}
	for _, test := range reject {
		t.Run(test.label, func(t *testing.T) {
			if _, ok := target.open(test.channel, test.message, now); ok {
				t.Fatal("unsafe relay event was accepted")
			}
		})
	}
}

func TestStudioBusRedisIsolation(t *testing.T) {
	url := os.Getenv("DRAWBIT_TEST_REDIS_URL")
	if testing.Short() || url == "" {
		t.Skip("requires a disposable Redis service")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(opts)
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	key := uuid.NewString()
	a, b := NewStudioBus(ctx, client, key), NewStudioBus(ctx, client, key)
	room, other := uuid.NewString(), uuid.NewString()
	inbox, isolated := make(chan studioWire, 8), make(chan studioWire, 8)
	roomContext, leave := context.WithCancel(ctx)
	defer leave()
	go b.subscribe(roomContext, room, func(event studioWire) { inbox <- event })
	go b.subscribe(ctx, other, func(event studioWire) { isolated <- event })
	for ctx.Err() == nil {
		count, err := client.PubSubNumSub(ctx, studioChannelPrefix+room, studioChannelPrefix+other).Result()
		if err != nil {
			t.Fatal(err)
		}
		if count[studioChannelPrefix+room] == 1 && count[studioChannelPrefix+other] == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	peer, connection := uuid.NewString(), uuid.NewString()
	for _, event := range []studioWire{
		{Type: "awareness", Peer: peer, Presence: peer, Connection: connection, Name: "Guest",
			Payload: base64.RawURLEncoding.EncodeToString(make([]byte, 29))},
		{Type: "update"},
		{Type: "leave", Peer: peer, Connection: connection},
	} {
		a.send(room, event)
		select {
		case got := <-inbox:
			if got != event {
				t.Fatalf("unexpected relay message %+v", got)
			}
		case <-ctx.Done():
			t.Fatal("a different process missed the room event")
		}
	}
	if len(isolated) != 0 {
		t.Fatal("a different room received an event")
	}
	leave()
	for ctx.Err() == nil {
		count, err := client.PubSubNumSub(ctx, studioChannelPrefix+room).Result()
		if err != nil {
			t.Fatal(err)
		}
		if count[studioChannelPrefix+room] == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("idle room stayed subscribed")
}
