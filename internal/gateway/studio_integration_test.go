package gateway

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/auth"
	authDomain "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/billing"
	"github.com/drawbit/backend/internal/modules/canvas"
	canvasDomain "github.com/drawbit/backend/internal/modules/canvas/domain"
	canvasRepo "github.com/drawbit/backend/internal/modules/canvas/infrastructure"
	"github.com/drawbit/backend/internal/modules/workspace"
	"github.com/drawbit/backend/internal/shared/config"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestStudioAdmissionWithPostgres(t *testing.T) {
	if testing.Short() || os.Getenv("DRAWBIT_TEST_DATABASE_URL") == "" {
		t.Skip("requires a migrated PostgreSQL test database")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, os.Getenv("DRAWBIT_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://localhost:3001"
	cfg.CORS.AllowedOrigins = []string{origin}
	cfg.Crypto = config.CryptoConfig{CanvasEnabled: true, AtRestKeyID: "studio-test",
		AtRestKeyBase64: base64.StdEncoding.EncodeToString(make([]byte, 32)), StudioPruningEnabled: true}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	accounts := auth.NewModule(pool, cfg, logger)
	canvases, err := canvas.NewModule(pool, cfg.Crypto, logger)
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(RouterDeps{Config: cfg, Logger: logger, DBPool: pool, AuthModule: accounts,
		BillingHandler: billing.NewModule(pool, cfg), CanvasModule: canvases, WorkspaceModule: workspace.NewModule(pool)})
	exec := func(sql string, values ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, values...); err != nil {
			t.Fatal(err)
		}
	}
	var requestNumber atomic.Uint32
	request := func(method, path, authorization, origin string, body any, expected int) json.RawMessage {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(data))
		req.RemoteAddr = fmt.Sprintf("[2001:db8::%x]:1234", requestNumber.Add(1))
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != expected {
			t.Fatalf("%s %s: got %d want %d (%s)", method, path, out.Code, expected, out.Body.String())
		}
		var envelope struct{ Data json.RawMessage }
		if expected != http.StatusNoContent {
			if err := json.Unmarshal(out.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
		}
		if strings.HasPrefix(path, "/live-sessions") && (out.Header().Get("Cache-Control") != "no-store" ||
			out.Header().Get("Referrer-Policy") != "no-referrer") {
			t.Fatal("room response was missing privacy headers")
		}
		return envelope.Data
	}
	cleanupExec := func(sql string, values ...any) {
		t.Helper()
		if _, err := pool.Exec(context.Background(), sql, values...); err != nil {
			t.Error(err)
		}
	}
	account := func(anonymous bool) (string, string) {
		t.Helper()
		id := uuid.NewString()
		exec("INSERT INTO users (id,subscription_tier,subscription_status,is_anonymous) VALUES ($1,'Plus','active',$2)", id, anonymous)
		t.Cleanup(func() {
			cleanupExec("DELETE FROM drawings WHERE user_id=$1", id)
			cleanupExec("DELETE FROM users WHERE id=$1", id)
		})
		jwt, _, err := accounts.TokenService.GenerateAccessToken(&authDomain.User{ID: id, IsAnonymous: anonymous})
		if err != nil {
			t.Fatal(err)
		}
		return id, "Bearer " + jwt
	}
	owner, host := account(false)
	memberID, member := account(false)
	_, anonymous := account(true)
	workspaceID, folderID, canvasID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec("INSERT INTO workspaces (id,name,owner_id) VALUES ($1,'Studio fixture',$2)", workspaceID, owner)
	t.Cleanup(func() {
		cleanupExec("DELETE FROM drawings WHERE workspace_id=$1", workspaceID)
		cleanupExec("DELETE FROM workspaces WHERE id=$1", workspaceID)
	})
	exec("INSERT INTO workspace_members (workspace_id,user_id,role) VALUES ($1,$2,'member')", workspaceID, memberID)
	exec("INSERT INTO folders (id,workspace_id,name,visibility,created_by) VALUES ($1,$2,'General','public',$3)", folderID, workspaceID, owner)
	workspaceCanvasPath := "/canvases/workspaces/" + workspaceID
	scene := map[string]any{"version": 1, "elements": []any{}, "notes": []any{map[string]string{"id": "private", "text": "Source-only note"}}}
	request("POST", workspaceCanvasPath, host, origin, map[string]any{
		"id": canvasID, "title": "Source-only title", "workspaceId": workspaceID, "folderId": folderID,
		"mutationId": uuid.NewString(), "payload": scene,
	}, 201)
	const rooms = "/live-sessions"
	randomSecret := func() string {
		return base64.RawURLEncoding.EncodeToString(randomBytes(32))
	}
	roomID, secondID := uuid.NewString(), uuid.NewString()
	link, guestSecret, replacement := randomSecret(), randomSecret(), randomSecret()
	block, err := aes.NewCipher(randomBytes(32))
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := randomBytes(aead.NonceSize())
	plain := []byte("Room-only snapshot")
	opaque := aead.Seal(bytes.Clone(nonce), nonce, plain, []byte(roomID))
	snapshot := base64.RawURLEncoding.EncodeToString(opaque)
	createBody := map[string]any{
		"roomId": roomID, "canvasId": canvasID, "workspaceId": workspaceID, "expectedRevision": 1,
		"includesNotes": false, "sealedSnapshot": snapshot, "linkSecret": link,
	}
	room, second := rooms+"/"+roomID, rooms+"/"+secondID
	draftID := uuid.NewString()
	draftPath := rooms + "/" + draftID
	draftHost, draftLink, draftGuest := randomSecret(), randomSecret(), randomSecret()
	draftBody := map[string]any{"roomId": draftID, "includesNotes": false, "sealedSnapshot": snapshot,
		"linkSecret": draftLink, "hostSecret": draftHost}
	madeDraft := request("POST", rooms+"/draft", "", origin, draftBody, 201)
	if retry := request("POST", rooms+"/draft", "", origin, draftBody, 201); !bytes.Equal(madeDraft, retry) {
		t.Fatal("draft retry allocated a different room")
	}
	var hasSource bool
	if err := pool.QueryRow(ctx, "SELECT source_canvas_id IS NOT NULL OR workspace_id IS NOT NULL OR host_id IS NOT NULL FROM canvas_studio_rooms WHERE id=$1", draftID).Scan(&hasSource); err != nil || hasSource {
		t.Fatalf("ad hoc room attached to a saved canvas: %v %v", hasSource, err)
	}
	draftBody["canvasId"] = canvasID
	request("POST", rooms+"/draft", "", origin, draftBody, 400)
	delete(draftBody, "canvasId")
	exec("UPDATE users SET display_name='Verified account' WHERE id=$1", memberID)
	withProfile := request("POST", draftPath+"/join/account", member, origin,
		map[string]string{"linkSecret": draftLink, "guestSecret": draftGuest, "displayName": "Spoofed"}, 200)
	if !strings.Contains(string(withProfile), "Verified account") || strings.Contains(string(withProfile), "Spoofed") {
		t.Fatal("account did not use verified profile name")
	}
	readPresence := func(data json.RawMessage) canvasDomain.StudioGuest {
		t.Helper()
		var joined canvasDomain.StudioGuestView
		if err := json.Unmarshal(data, &joined); err != nil || joined.Guest.PresenceID == "" {
			t.Fatalf("missing participant presence identity: %v", err)
		}
		return joined.Guest
	}
	accountTab := readPresence(withProfile)
	anotherAccountTab := readPresence(request("POST", draftPath+"/join/account", member, origin,
		map[string]string{"linkSecret": draftLink, "guestSecret": randomSecret()}, 200))
	guestWithSameName := readPresence(request("POST", draftPath+"/join", "", origin,
		map[string]string{"linkSecret": draftLink, "guestSecret": randomSecret(), "displayName": "Verified account"}, 200))
	if accountTab.PresenceID != anotherAccountTab.PresenceID || accountTab.ID == anotherAccountTab.ID ||
		accountTab.PresenceID == memberID || guestWithSameName.PresenceID == accountTab.PresenceID ||
		guestWithSameName.PresenceID != guestWithSameName.ID {
		t.Fatal("roster identity conflated guests, admissions, or account IDs")
	}
	request("POST", draftPath+"/participants", host, origin, nil, 404)
	request("POST", draftPath+"/participants", "StudioHost "+draftHost, origin, nil, 200)
	fileHash := sha256.Sum256([]byte("room image fixture"))
	fileID := hex.EncodeToString(fileHash[:])
	sealedImage := randomBytes(128)
	requestImage := func(method, path, authority string, data []byte, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(data))
		req.RemoteAddr = fmt.Sprintf("[2001:db8::%x]:1234", requestNumber.Add(1))
		req.Header.Set("Origin", origin)
		req.Header.Set("Authorization", authority)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != status || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("image request expected %d, got %d", status, rec.Code)
		}
		return rec.Body.Bytes()
	}
	draftAsset := draftPath + "/assets/" + fileID
	requestImage("PUT", draftAsset, "StudioHost "+draftHost, sealedImage, 204)
	image := requestImage("GET", draftAsset, "Room "+draftGuest, nil, 200)
	if !bytes.Equal(image, sealedImage) {
		t.Fatal("room image ciphertext changed")
	}
	requestImage("GET", draftAsset, "Room "+randomSecret(), nil, 404)
	guestHash := sha256.Sum256([]byte("guest image fixture"))
	guestFile := hex.EncodeToString(guestHash[:])
	requestImage("PUT", draftPath+"/admission/assets/"+guestFile, "Room "+draftGuest, sealedImage, 204)
	requestImage("GET", draftPath+"/assets/"+guestFile, "Room "+draftGuest, nil, 200)
	request("DELETE", draftPath, "StudioHost "+randomSecret(), origin, nil, 404)
	request("DELETE", draftPath, "StudioHost "+draftHost, origin, nil, 204)
	request("POST", draftPath+"/admission/status", "Room "+draftGuest, origin, nil, 404)
	requestImage("GET", draftAsset, "Room "+draftGuest, nil, 404)
	t.Cleanup(func() { cleanupExec("DELETE FROM canvas_studio_rooms WHERE id=$1", draftID) })
	admit := func(room, link, guest string, expected int) json.RawMessage {
		t.Helper()
		return request("POST", room+"/join?replay=2", "", origin, map[string]string{
			"linkSecret": link, "guestSecret": guest, "displayName": " Guest One ",
		}, expected)
	}
	request("POST", rooms, "", origin, createBody, 401)
	request("POST", rooms, anonymous, origin, createBody, 404)
	request("POST", rooms, member, origin, createBody, 404)
	request("POST", rooms, host, "http://localhost:3002", createBody, 403)
	createBody["expectedRevision"] = 2
	request("POST", rooms, host, origin, createBody, 409)
	createBody["expectedRevision"] = 1
	first := request("POST", rooms, host, origin, createBody, 201)
	if retry := request("POST", rooms, host, origin, createBody, 201); !bytes.Equal(first, retry) {
		t.Fatal("room creation retry changed the response")
	}
	var storedDigest, storedSnapshot []byte
	if err := pool.QueryRow(ctx, "SELECT link_digest,sealed_snapshot FROM canvas_studio_rooms WHERE id=$1", roomID).
		Scan(&storedDigest, &storedSnapshot); err != nil {
		t.Fatal(err)
	}
	linkRaw, _ := base64.RawURLEncoding.DecodeString(link)
	wantDigest := sha256.Sum256(linkRaw)
	if !bytes.Equal(wantDigest[:], storedDigest) || !bytes.Equal(opaque, storedSnapshot) || strings.Contains(string(first), link) {
		t.Fatal("storage or creation response exposed unexpected credentials or snapshot data")
	}
	createBody["roomId"], createBody["linkSecret"] = secondID, randomSecret()
	request("POST", rooms, host, origin, createBody, 201)
	separateRoomSecret := randomSecret()
	separateRoomTab := readPresence(request("POST", second+"/join/account", member, origin, map[string]string{
		"linkSecret": createBody["linkSecret"].(string), "guestSecret": separateRoomSecret,
	}, 200))
	if separateRoomTab.PresenceID == accountTab.PresenceID {
		t.Fatal("account presence identity correlated across rooms")
	}
	request("DELETE", second+"/admission", "Room "+separateRoomSecret, origin, nil, 204)
	request("POST", room+"/participants", host, origin, nil, 200)
	admit(second, link, guestSecret, 404)
	admit(room, link, link, 400)
	joined := admit(room, link, guestSecret, 200)
	var view canvasDomain.StudioGuestView
	if err := json.Unmarshal(joined, &view); err != nil ||
		view.RoomID != roomID || view.Guest.Name != "Guest One" || view.Guest.ID == "" ||
		view.SealedSnapshot != snapshot || view.IncludesNotes {
		t.Fatalf("unexpected guest view: %s (%v)", joined, err)
	}
	for _, private := range []string{canvasID, workspaceID, owner, link, guestSecret, "Source-only"} {
		if strings.Contains(string(joined), private) {
			t.Fatal("guest view included source metadata or a secret")
		}
	}
	participants := request("POST", room+"/participants", host, origin, nil, 200)
	if !strings.Contains(string(participants), "Guest One") {
		t.Fatal("host could not see admitted participant")
	}
	request("POST", room+"/participants", member, origin, nil, 404)
	request("POST", room+"/participants", "Room "+guestSecret, origin, nil, 401)
	probe := request("POST", room+"/admission/status", "Room "+guestSecret, origin, nil, 200)
	if strings.Contains(string(probe), "sealedSnapshot") {
		t.Fatal("status carried room snapshot")
	}
	if retry := admit(room, link, guestSecret, 200); !bytes.Equal(joined, retry) {
		t.Fatal("join retry changed the admitted participant")
	}
	request("GET", workspaceCanvasPath+"/"+canvasID, "Room "+guestSecret, origin, nil, 401)
	request("POST", second+"/admission/resume", "Room "+guestSecret, origin, nil, 404)
	request("POST", room+"/admission/resume", host, origin, nil, 404)
	studioStore := canvasRepo.NewRepository(pool)
	guestDigest, _ := canvasDomain.StudioSecretDigest(guestSecret)
	updateID := uuid.NewString()
	if err := studioStore.AppendStudioUpdate(ctx, roomID, guestDigest, updateID, opaque); err != nil {
		t.Fatal(err)
	}
	if err := studioStore.AppendStudioUpdate(ctx, roomID, guestDigest, updateID, opaque); err != nil {
		t.Fatal(err)
	}
	if err := studioStore.AppendStudioUpdate(ctx, roomID, guestDigest, updateID, randomBytes(29)); err == nil {
		t.Fatal("changed replay was accepted")
	}
	updates, latest, err := studioStore.ReadStudioUpdates(ctx, roomID, guestDigest, 0)
	if err != nil || latest != 1 || len(updates) != 1 || updates[0].ID != updateID || !bytes.Equal(opaque, updates[0].Ciphertext) {
		t.Fatalf("durable studio log inconsistent: %+v %d %v", updates, latest, err)
	}
	if _, _, err := studioStore.ReadStudioUpdates(ctx, secondID, guestDigest, 0); err == nil {
		t.Fatal("room replay crossed rooms")
	}
	checkpointPath := room + "/checkpoint"
	checkpointRead := room + "/admission/checkpoint"
	body := map[string]any{"through": 1, "ciphertext": snapshot}
	request("PUT", checkpointPath, "Room "+guestSecret, origin, body, 401)
	request("PUT", checkpointPath, member, origin, body, 404)
	request("GET", second+"/admission/checkpoint", "Room "+guestSecret, origin, nil, 404)
	request("GET", checkpointRead, "Room "+randomSecret(), origin, nil, 404)
	body["through"] = 2
	request("PUT", checkpointPath, host, origin, body, 409)
	body["through"] = 1
	request("PUT", checkpointPath, host, origin, body, 204)
	if err := studioStore.AppendStudioUpdate(ctx, roomID, guestDigest, uuid.NewString(), opaque); err != nil {
		t.Fatal(err)
	}
	nextCiphertext := base64.RawURLEncoding.EncodeToString(randomBytes(29))
	if err := studioStore.SetStudioReplayCapability(ctx, roomID, guestDigest, true, 0); err != nil {
		t.Fatal(err)
	}
	request("PUT", checkpointPath, host, origin, map[string]any{
		"through": 2, "ciphertext": nextCiphertext, "base": 1, "baseDigest": randomSecret(),
	}, 204)
	request("PUT", checkpointPath, host, origin, body, 204)
	latestCheckpoint := request("GET", checkpointRead, "Room "+guestSecret, origin, nil, 200)
	var actual struct {
		Through    int    `json:"through"`
		Ciphertext string `json:"ciphertext"`
	}
	if err := json.Unmarshal(latestCheckpoint, &actual); err != nil || actual.Through != 2 || actual.Ciphertext != nextCiphertext {
		t.Fatalf("unexpected checkpoint: %s (%v)", latestCheckpoint, err)
	}
	historyBeforePruning, _, err := studioStore.ReadStudioUpdates(ctx, roomID, guestDigest, 0)
	if err != nil || len(historyBeforePruning) != 2 {
		t.Fatalf("publishing affected full replay: %v (%d updates)", err, len(historyBeforePruning))
	}
	for i := 3; i <= 4; i++ {
		if err := studioStore.AppendStudioUpdate(ctx, roomID, guestDigest, uuid.NewString(), opaque); err != nil {
			t.Fatal(err)
		}
	}
	thirdCiphertext := randomBytes(49)
	legacySecret := randomSecret()
	request("POST", room+"/join", "", origin, map[string]string{
		"linkSecret": link, "guestSecret": legacySecret, "displayName": "Legacy guest",
	}, 200)
	legacyDigest, _ := canvasDomain.StudioSecretDigest(legacySecret)
	for _, capable := range []bool{false, true} {
		if err := studioStore.SetStudioReplayCapability(ctx, roomID, legacyDigest, capable, 0); err != nil {
			t.Fatal(err)
		}
	}
	nextBytes, _ := base64.RawURLEncoding.DecodeString(nextCiphertext)
	nextDigest := sha256.Sum256(nextBytes)
	request("PUT", checkpointPath, host, origin, map[string]any{
		"through": 3, "ciphertext": base64.RawURLEncoding.EncodeToString(thirdCiphertext),
		"base": 2, "baseDigest": base64.RawURLEncoding.EncodeToString(nextDigest[:]),
	}, 204)
	if changes, _, err := studioStore.ReadStudioUpdates(ctx, roomID, guestDigest, 0); err != nil || len(changes) != 4 {
		t.Fatalf("a legacy grant lost its full replay: %v (%d updates)", err, len(changes))
	}
	request("DELETE", room+"/admission", "Room "+legacySecret, origin, nil, 204)
	thirdDigest := sha256.Sum256(thirdCiphertext)
	request("PUT", checkpointPath, host, origin, map[string]any{
		"through": 4, "ciphertext": snapshot,
		"base": 3, "baseDigest": base64.RawURLEncoding.EncodeToString(thirdDigest[:]),
	}, 204)
	request("POST", room+"/join", "", origin, map[string]string{
		"linkSecret": link, "guestSecret": randomSecret(), "displayName": "Legacy guest",
	}, 400)
	request("POST", room+"/admission/resume", "Room "+guestSecret, origin, nil, 400)
	if err := studioStore.SetStudioReplayCapability(ctx, roomID, guestDigest, false, 2); !errors.Is(err, canvasDomain.ErrStudioReplayUpgrade) {
		t.Fatalf("legacy socket could replay below the retained floor: %v", err)
	}
	recovery := request("GET", checkpointRead+"?recovery=1", "Room "+guestSecret, origin, nil, 200)
	if err := json.Unmarshal(recovery, &actual); err != nil || actual.Through != 3 ||
		actual.Ciphertext != base64.RawURLEncoding.EncodeToString(thirdCiphertext) {
		t.Fatalf("unexpected recovery checkpoint: %s (%v)", recovery, err)
	}
	if _, _, err := studioStore.ReadStudioUpdates(ctx, roomID, guestDigest, 2); !errors.Is(err, canvasDomain.ErrStudioReplayPosition) {
		t.Fatalf("outdated replay cursor was not rejected: %v", err)
	}
	if tail, max, err := studioStore.ReadStudioUpdates(ctx, roomID, guestDigest, 3); err != nil ||
		max != 4 || len(tail) != 1 || tail[0].Sequence != 4 {
		t.Fatalf("compacted replay lost its tail: %+v (latest %d, %v)", tail, max, err)
	}
	var used, count int
	if err := pool.QueryRow(ctx, `SELECT sync_bytes,(SELECT count(*) FROM canvas_studio_update_receipts WHERE room_id=$1)
		FROM canvas_studio_rooms WHERE id=$1`, roomID).Scan(&used, &count); err != nil || used != len(opaque) || count != 3 {
		t.Fatalf("pruning did not release bytes and retain receipts: %d, %d, %v", used, count, err)
	}
	if err := studioStore.AppendStudioUpdate(ctx, roomID, guestDigest, updateID, opaque); err != nil {
		t.Fatalf("compacted retry was rejected: %v", err)
	}
	if err := studioStore.AppendStudioUpdate(ctx, roomID, guestDigest, updateID, randomBytes(29)); err == nil {
		t.Fatal("compacted replay allowed changing an existing update ID")
	}
	if err := studioStore.AppendStudioUpdate(ctx, roomID, guestDigest, uuid.NewString(), opaque); err != nil {
		t.Fatal(err)
	}
	if tail, max, err := studioStore.ReadStudioUpdates(ctx, roomID, guestDigest, 4); err != nil ||
		max != 5 || len(tail) != 1 || tail[0].Sequence != 5 {
		t.Fatalf("retry duplicated an entry or append lost its sequence: %+v (%d, %v)", tail, max, err)
	}
	// Reach the former lifetime cutoff with a gap-free retained tail.
	exec(`INSERT INTO canvas_studio_updates(room_id,sequence,update_id,ciphertext)
		SELECT $1,n,gen_random_uuid(),$2 FROM generate_series(6,$3) AS n`, roomID, opaque, canvasDomain.StudioMaxUpdates)
	exec(`UPDATE canvas_studio_rooms SET sync_sequence=$2,sync_bytes=($2-sync_floor)*$3
		WHERE id=$1`, roomID, canvasDomain.StudioMaxUpdates, len(opaque))
	for i := 0; i < 3; i++ {
		if err := studioStore.AppendStudioUpdate(ctx, roomID, guestDigest, uuid.NewString(), opaque); err != nil {
			t.Fatalf("compacted room could not exceed the previous lifetime cutoff: %v", err)
		}
	}
	var atCapacity *api.AppError
	if err := studioStore.AppendStudioUpdate(ctx, roomID, guestDigest, uuid.NewString(), opaque); !errors.As(err, &atCapacity) ||
		atCapacity.HTTPStatus != http.StatusTooManyRequests {
		t.Fatalf("retained update limit was bypassed: %v", err)
	}
	replaySecret := randomSecret()
	admit(second, createBody["linkSecret"].(string), replaySecret, 200)
	t.Run("full log preserves paginated replay", func(t *testing.T) {
		digest, _ := canvasDomain.StudioSecretDigest(replaySecret)
		if err := studioStore.SetStudioReplayCapability(ctx, secondID, digest, true, 0); err != nil {
			t.Fatal(err)
		}

		const tailBytes = 29
		packet := randomBytes(canvasDomain.StudioMaxUpdateBytes)
		firstID := uuid.NewString()
		firstPacket := packet[:len(packet)-tailBytes]
		if err := studioStore.AppendStudioUpdate(ctx, secondID, digest, firstID, firstPacket); err != nil {
			t.Fatal(err)
		}
		wantCount := canvasDomain.StudioMaxLogBytes / len(packet)
		for i := 1; i < wantCount; i++ {
			if err := studioStore.AppendStudioUpdate(ctx, secondID, digest, uuid.NewString(), packet); err != nil {
				t.Fatalf("append packet %d: %v", i+1, err)
			}
		}
		rejectedID := uuid.NewString()
		assertFull := func(id string, payload []byte) {
			t.Helper()
			appendErr := studioStore.AppendStudioUpdate(ctx, secondID, digest, id, payload)
			var failure *api.AppError
			if !errors.As(appendErr, &failure) || failure.HTTPStatus != http.StatusTooManyRequests {
				t.Fatalf("expected a storage limit error, got %v", appendErr)
			}
		}
		assertFull(rejectedID, packet[:tailBytes+1])
		lastID := uuid.NewString()
		if err := studioStore.AppendStudioUpdate(ctx, secondID, digest, lastID, packet[:tailBytes]); err != nil {
			t.Fatalf("the rejected update consumed the remaining space: %v", err)
		}
		assertFull(rejectedID, packet[:tailBytes])
		if err := studioStore.AppendStudioUpdate(ctx, secondID, digest, firstID, firstPacket); err != nil {
			t.Fatalf("retry of an accepted update was rejected at capacity: %v", err)
		}

		replay := canvasRepo.NewRepository(pool)
		var total int
		for after := 0; after < wantCount+1; {
			page, last, err := replay.ReadStudioUpdates(ctx, secondID, digest, after)
			if err != nil || len(page) == 0 || last != wantCount+1 {
				t.Fatalf("read after %d: %d updates, latest %d, error %v", after, len(page), last, err)
			}
			for _, update := range page {
				after++
				if update.Sequence != after || update.ID == rejectedID {
					t.Fatalf("unexpected update at sequence %d: %d, %s", after, update.Sequence, update.ID)
				}
				wantPacket := packet
				switch after {
				case 1:
					wantPacket = firstPacket
					if update.ID != firstID {
						t.Fatalf("first update ID changed: %s", update.ID)
					}
				case wantCount + 1:
					wantPacket = packet[:tailBytes]
					if update.ID != lastID {
						t.Fatalf("last update ID changed: %s", update.ID)
					}
				}
				if !bytes.Equal(update.Ciphertext, wantPacket) {
					t.Fatalf("ciphertext changed at sequence %d", after)
				}
				total += len(update.Ciphertext)
			}
		}
		if total != canvasDomain.StudioMaxLogBytes {
			t.Fatalf("replayed %d bytes, want %d", total, canvasDomain.StudioMaxLogBytes)
		}
		manager := canvasDomain.StudioManager{AccountID: owner}
		base := canvasDomain.StudioCheckpoint{Through: wantCount, Ciphertext: packet[:tailBytes]}
		if err := studioStore.WriteStudioCheckpoint(ctx, secondID, manager, base); err != nil {
			t.Fatal(err)
		}
		baseDigest := sha256.Sum256(base.Ciphertext)
		head := canvasDomain.StudioCheckpoint{
			Through: wantCount + 1, Ciphertext: packet[:tailBytes+1], Base: base.Through, BaseDigest: baseDigest[:],
		}
		if err := studioStore.WriteStudioCheckpoint(ctx, secondID, manager, head); err != nil {
			t.Fatal(err)
		}
		if err := studioStore.AppendStudioUpdate(ctx, secondID, digest, rejectedID, packet); err != nil {
			t.Fatalf("compaction did not reopen write capacity in a full room: %v", err)
		}
		tail, last, err := replay.ReadStudioUpdates(ctx, secondID, digest, base.Through)
		if err != nil || last != wantCount+2 || len(tail) != 2 || tail[0].ID != lastID || tail[1].ID != rejectedID {
			t.Fatalf("full-room compaction changed the tail: %d updates, latest %d, %v", len(tail), last, err)
		}
	})
	request("DELETE", room, member, origin, nil, 404)
	var originalRoomExpiry, nearGrantExpiry time.Time
	if err := pool.QueryRow(ctx, "SELECT expires_at FROM canvas_studio_rooms WHERE id=$1", roomID).
		Scan(&originalRoomExpiry); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `UPDATE canvas_studio_guests SET expires_at=clock_timestamp()+interval '30 seconds'
		WHERE room_id=$1 AND id=$2 RETURNING expires_at`, roomID, view.Guest.ID).
		Scan(&nearGrantExpiry); err != nil {
		t.Fatal(err)
	}
	request("POST", room+"/admission/status", "Room "+guestSecret, origin, nil, 200)
	statusView, err := studioStore.ResumeStudio(ctx, roomID, guestDigest, false)
	if err != nil || !statusView.Guest.ExpiresAt.Equal(nearGrantExpiry) {
		t.Fatalf("status request changed the expiry: %s (%v)", statusView.Guest.ExpiresAt, err)
	}
	renewed, err := studioStore.RenewStudioAdmission(ctx, roomID, guestDigest)
	if err != nil || !renewed.After(nearGrantExpiry.Add(13*time.Minute)) {
		t.Fatalf("connected participant did not get a fresh lease: %s (%v)", renewed, err)
	}
	if _, err := studioStore.RenewStudioAdmission(ctx, secondID, guestDigest); err == nil {
		t.Fatal("a grant was able to renew in a different room")
	}
	var roomCutoff time.Time
	if err := pool.QueryRow(ctx, `UPDATE canvas_studio_rooms SET expires_at=clock_timestamp()+interval '2 minutes'
		WHERE id=$1 RETURNING expires_at`, roomID).Scan(&roomCutoff); err != nil {
		t.Fatal(err)
	}
	capped, err := studioStore.RenewStudioAdmission(ctx, roomID, guestDigest)
	if err != nil || !capped.Equal(roomCutoff) {
		t.Fatalf("renewal did not respect room expiry: %s vs %s (%v)", capped, roomCutoff, err)
	}
	exec("UPDATE canvas_studio_rooms SET expires_at=$2 WHERE id=$1", roomID, originalRoomExpiry)
	exec("UPDATE canvas_studio_guests SET expires_at=statement_timestamp()-interval '1 second' WHERE room_id=$1 AND id=$2", roomID, view.Guest.ID)
	request("POST", room+"/admission/resume", "Room "+guestSecret, origin, nil, 404)
	if _, err := studioStore.RenewStudioAdmission(ctx, roomID, guestDigest); err == nil {
		t.Fatal("an expired grant was revived")
	}
	admit(room, link, guestSecret, 200)

	rotate := map[string]any{"expectedGeneration": 1, "linkSecret": replacement}
	request("POST", room+"/rotate-link", member, origin, rotate, 404)
	rotated := request("POST", room+"/rotate-link", host, origin, rotate, 200)
	if continued := request("POST", room+"/rotate-link", host, origin, rotate, 200); !bytes.Equal(rotated, continued) {
		t.Fatal("link rotation retry changed the result")
	}
	request("POST", room+"/rotate-link", host, origin, map[string]any{"expectedGeneration": 1, "linkSecret": randomSecret()}, 404)
	admit(room, link, randomSecret(), 404)
	request("POST", room+"/admission/resume?replay=2", "Room "+guestSecret, origin, nil, 200)
	request("DELETE", room+"/admission", "Room "+guestSecret, origin, nil, 204)
	request("POST", room+"/admission/resume", "Room "+guestSecret, origin, nil, 404)
	if _, err := studioStore.RenewStudioAdmission(ctx, roomID, guestDigest); err == nil {
		t.Fatal("a revoked grant was revived")
	}
	activeGuest := randomSecret()
	admit(room, replacement, activeGuest, 200)
	for i := 1; i < canvasDomain.StudioGuestsPerRoom; i++ {
		admit(room, replacement, randomSecret(), 200)
	}
	admit(room, replacement, randomSecret(), 429)
	exec("UPDATE users SET subscription_status='canceled' WHERE id=$1", owner)
	admit(room, replacement, randomSecret(), 404)
	request("POST", room+"/admission/resume", "Room "+activeGuest, origin, nil, 404)
	request("GET", checkpointRead, "Room "+activeGuest, origin, nil, 404)
	exec("UPDATE users SET subscription_status='active' WHERE id=$1", owner)
	exec("UPDATE drawings SET deleted_at=statement_timestamp(),deleted_by=$2 WHERE id=$1", canvasID, owner)
	request("POST", room+"/admission/resume", "Room "+activeGuest, origin, nil, 404)
	exec("UPDATE drawings SET deleted_at=NULL,deleted_by=NULL WHERE id=$1", canvasID)
	resultPath := workspaceCanvasPath + "/" + canvasID
	newScene := map[string]any{"version": 1, "elements": []any{map[string]string{"id": "guestShape", "type": "rectangle"}}, "notes": []any{map[string]string{"id": "injected", "text": "Ignore this note"}}}
	apply := map[string]any{"studioRoomId": roomID, "expectedRevision": 1,
		"mutationId": uuid.NewString(), "payload": newScene}
	request("PUT", resultPath, member, origin, apply, 404)
	request("PUT", resultPath, "Room "+activeGuest, origin, apply, 401)
	apply["studioRoomId"] = draftID
	request("PUT", resultPath, host, origin, apply, 404)
	apply["studioRoomId"] = roomID
	saved := request("PUT", resultPath, host, origin, apply, 200)
	if replay := request("PUT", resultPath, host, origin, apply, 200); !bytes.Equal(saved, replay) {
		t.Fatal("Studio apply retry changed the save acknowledgement")
	}
	result := request("GET", resultPath, host, origin, nil, 200)
	if !bytes.Contains(result, []byte("Source-only note")) || !bytes.Contains(result, []byte("guestShape")) || bytes.Contains(result, []byte("Ignore this note")) {
		t.Fatalf("Studio apply failed to preserve the original private notes: %s", result)
	}
	history := request("GET", resultPath+"/versions", host, origin, nil, 200)
	if bytes.Count(history, []byte("Studio session")) != 1 {
		t.Fatalf("Studio apply must write exactly one checkpoint: %s", history)
	}
	apply["studioRoomId"], apply["mutationId"] = secondID, uuid.NewString()
	request("PUT", resultPath, host, origin, apply, 409)
	apply["expectedRevision"] = 2
	request("PUT", resultPath, host, origin, apply, 404)
	request("DELETE", room, host, origin, nil, 204)
	request("DELETE", room, host, origin, nil, 204)
	request("POST", room+"/admission/resume", "Room "+activeGuest, origin, nil, 404)
	activeDigest, _ := canvasDomain.StudioSecretDigest(activeGuest)
	if _, err := studioStore.RenewStudioAdmission(ctx, roomID, activeDigest); err == nil {
		t.Fatal("an ended room renewed a participant")
	}
	admit(room, replacement, randomSecret(), 404)
	var storedChanges int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM canvas_studio_updates WHERE room_id=$1", roomID).Scan(&storedChanges); err != nil || storedChanges != 0 {
		t.Fatalf("ended room retained encrypted changes: %d %v", storedChanges, err)
	}
	var checkpointRetained bool
	if err := pool.QueryRow(ctx, "SELECT checkpoint_ciphertext IS NOT NULL OR recovery_ciphertext IS NOT NULL FROM canvas_studio_rooms WHERE id=$1", roomID).Scan(&checkpointRetained); err != nil || checkpointRetained {
		t.Fatalf("ended room retained its checkpoint: %v %v", checkpointRetained, err)
	}
	var receipts int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM canvas_studio_update_receipts WHERE room_id=$1", roomID).Scan(&receipts); err != nil || receipts != 0 {
		t.Fatalf("ended room retained %d update receipts (%v)", receipts, err)
	}
	var guestCount int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM canvas_studio_guests WHERE room_id=$1", roomID).Scan(&guestCount); err != nil || guestCount != 0 {
		t.Fatalf("ended room retained %d grants (%v)", guestCount, err)
	}
	exec("UPDATE canvas_studio_rooms SET expires_at=statement_timestamp()-interval '1 second', created_at=statement_timestamp()-interval '5 hours' WHERE id=$1", secondID)
	admit(second, createBody["linkSecret"].(string), randomSecret(), 404)
	if err := canvasRepo.NewRepository(pool).CleanupExpiredStudio(ctx); err != nil {
		t.Fatal(err)
	}
	var roomCount int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM canvas_studio_rooms WHERE id=$1", secondID).Scan(&roomCount); err != nil || roomCount != 0 {
		t.Fatalf("expired room remained (%d, %v)", roomCount, err)
	}
}

func randomBytes(length int) []byte {
	value := make([]byte, length)
	rand.Read(value)
	return value
}
