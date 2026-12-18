package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/auth"
	authDomain "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/billing"
	"github.com/drawbit/backend/internal/modules/canvas"
	canvasApp "github.com/drawbit/backend/internal/modules/canvas/application"
	canvasRepo "github.com/drawbit/backend/internal/modules/canvas/infrastructure"
	"github.com/drawbit/backend/internal/modules/workspace"
	workspaceDomain "github.com/drawbit/backend/internal/modules/workspace/domain"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type canvasAssetStore struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func (s *canvasAssetStore) PutObject(_ context.Context, key string, data []byte, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = bytes.Clone(data)
	return nil
}

func (s *canvasAssetStore) GetObject(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if data, ok := s.objects[key]; ok {
		return bytes.Clone(data), nil
	}
	return nil, fmt.Errorf("object is missing")
}

func (s *canvasAssetStore) DeleteObject(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	return nil
}

type canvasTestResponse struct {
	Error struct {
		Code    string
		Details map[string]int64
	}
	Data struct {
		Canvas struct {
			ID, UserID, CreatedBy, Title, FolderID string
			Revision, CreatedAt, UpdatedAt         int64
		}
		Payload    json.RawMessage
		Items      []struct{ ID string }
		NextCursor *string
		Version    struct {
			ID, Label      string
			SourceRevision int64
		}
	}
}

func TestPersonalCanvasHTTPWithPostgres(t *testing.T) {
	if testing.Short() || os.Getenv("DRAWBIT_TEST_DATABASE_URL") == "" {
		t.Skip("requires a migrated PostgreSQL test database")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, os.Getenv("DRAWBIT_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Crypto = config.CryptoConfig{
		CanvasEnabled: true, AtRestKeyID: "integration-v1", AtRestKeyBase64: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	authModule := auth.NewModule(pool, cfg, logger)
	canvasModule, err := canvas.NewModule(pool, cfg.Crypto, logger)
	if err != nil {
		t.Fatal(err)
	}
	assetStore := &canvasAssetStore{objects: make(map[string][]byte)}
	canvasModule.SetObjectStore(assetStore)
	deps := RouterDeps{Config: cfg, Logger: logger, DBPool: pool, AuthModule: authModule,
		BillingHandler: billing.NewModule(pool, cfg), CanvasModule: canvasModule, WorkspaceModule: workspace.NewModule(pool)}
	router := NewRouter(deps)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	account := func(anonymous bool) (string, string) {
		t.Helper()
		id := uuid.NewString()
		exec("INSERT INTO users (id, is_anonymous, display_name) VALUES ($1, $2, 'Canvas tester')", id, anonymous)
		t.Cleanup(func() {
			if _, err := pool.Exec(context.Background(), "DELETE FROM drawings WHERE user_id = $1", id); err != nil {
				t.Error(err)
			}
			if _, err := pool.Exec(context.Background(), "DELETE FROM users WHERE id = $1", id); err != nil {
				t.Error(err)
			}
		})
		token, _, err := authModule.TokenService.GenerateAccessToken(&authDomain.User{
			ID: id, IsAnonymous: anonymous, SubscriptionTier: authDomain.TierFree, SubscriptionStatus: authDomain.StatusInactive,
		})
		if err != nil {
			t.Fatal(err)
		}
		return id, token
	}
	t.Cleanup(pool.Close)
	owner, staleFree := account(false)
	other, outsider := account(false)
	_, guest := account(true)

	var requestNumber atomic.Uint32
	do := func(router http.Handler, method, path, token, media, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/canvases"+path, strings.NewReader(body))
		// These requests exercise canvas behavior; middleware tests cover IP rate limiting.
		req.RemoteAddr = fmt.Sprintf("[2001:db8::%x]:1234", requestNumber.Add(1))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if media != "" {
			req.Header.Set("Content-Type", media)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	decode := func(rec *httptest.ResponseRecorder, status int, code string) canvasTestResponse {
		t.Helper()
		var out canvasTestResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("bad envelope (%d): %v", rec.Code, err)
		}
		if rec.Code != status || out.Error.Code != code || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("HTTP %d (%s), expected %d (%s): %s", rec.Code, out.Error.Code, status, code, rec.Body)
		}
		return out
	}
	request := func(method, path, token, body string, status int, code string) canvasTestResponse {
		t.Helper()
		return decode(do(router, method, path, token, "application/json", body), status, code)
	}
	create := func(id, mutation, title, payload string) string {
		return `{"id":"` + id + `","mutationId":"` + mutation + `","workspaceId":null,"folderId":null,"title":"` + title + `","payload":` + payload + `}`
	}
	save := func(revision int, mutation, payload string) string {
		body, err := json.Marshal(map[string]any{"expectedRevision": revision, "mutationId": mutation, "payload": json.RawMessage(payload)})
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}

	disabled, err := canvas.NewModule(pool, config.CryptoConfig{}, logger)
	if err != nil {
		t.Fatal(err)
	}
	disabledDeps := deps
	disabledDeps.CanvasModule = disabled
	decode(do(NewRouter(disabledDeps), "GET", "", staleFree, "", ""), 503, "CLOUD_CANVAS_UNAVAILABLE")
	request("GET", "", "", "", 401, "UNAUTHORIZED")
	request("GET", "?token="+url.QueryEscape(staleFree), "", "", 401, "UNAUTHORIZED")
	request("GET", "", guest, "", 402, "PLUS_REQUIRED")
	request("GET", "", staleFree, "", 402, "PLUS_REQUIRED")

	exec("UPDATE users SET subscription_tier='Plus', subscription_status='trialing' WHERE id = $1", owner)
	exec("UPDATE users SET subscription_tier='Plus', subscription_status='active' WHERE id = $1", other)
	id, draftMutation := uuid.NewString(), uuid.NewString()
	path := "/" + id
	scene := `{"version":1,"elements":[{"id":"shape","type":"rectangle","arbitrary":{"units":[1,2]}}],"notes":[{"id":"note","text":"encrypted-marker-🐣","onCanvas":false}]}`
	scene2 := strings.Replace(scene, "encrypted-marker-", "second-edit-", 1)
	createBody := create(id, draftMutation, "  Alpha %_  ", scene)
	first := request("POST", "", staleFree, createBody, 201, "")
	if first.Data.Canvas.Revision != 1 || first.Data.Canvas.Title != "Alpha %_" || first.Data.Canvas.UserID != owner ||
		first.Data.Canvas.CreatedBy != owner || first.Data.Canvas.CreatedAt != first.Data.Canvas.UpdatedAt {
		t.Fatalf("unexpected create metadata: %+v", first.Data.Canvas)
	}
	if replay := request("POST", "", staleFree, createBody, 201, ""); replay.Data.Canvas != first.Data.Canvas {
		t.Fatal("create replay changed metadata")
	}
	request("POST", "", outsider, createBody, 409, "CANVAS_MUTATION_CONFLICT")
	request("POST", "", staleFree, create(id, draftMutation, "different", scene), 409, "CANVAS_MUTATION_CONFLICT")
	request("GET", path, outsider, "", 404, "NOT_FOUND")
	request("PUT", path, outsider, save(1, uuid.NewString(), scene2), 404, "NOT_FOUND")
	if list := request("GET", "", outsider, "", 200, ""); len(list.Data.Items) != 0 {
		t.Fatal("another account's canvas appeared in library")
	}

	t.Run("images survive cloud saves and checkpoint reads", func(t *testing.T) {
		imageCanvas := uuid.NewString()
		imageScene := `{"version":1,"elements":[],"notes":[]}`
		imagePath := "/" + imageCanvas
		request("POST", "", staleFree, create(imageCanvas, uuid.NewString(), "Image fixture", imageScene), 201, "")
		var imageBody bytes.Buffer
		if err := png.Encode(&imageBody, image.NewNRGBA(image.Rect(0, 0, 8, 12))); err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(imageBody.Bytes())
		file := hex.EncodeToString(digest[:])
		assetPath := imagePath + "/assets/" + file
		sceneWithImage := `{"version":1,"elements":[{"id":"image","type":"image","fileId":"` + file + `"}],"notes":[]}`
		request("PUT", imagePath, staleFree, save(1, uuid.NewString(), sceneWithImage), 424, "CANVAS_ASSET_MISSING")
		decode(do(router, "PUT", assetPath, staleFree, "image/png", imageBody.String()), 200, "")
		decode(do(router, "PUT", assetPath, staleFree, "image/png", imageBody.String()), 200, "")
		decode(do(router, "GET", assetPath, outsider, "", ""), 404, "NOT_FOUND")
		request("PUT", imagePath, staleFree, save(1, uuid.NewString(), sceneWithImage), 200, "")
		got := do(router, "GET", assetPath, staleFree, "", "")
		if got.Code != 200 || !bytes.Equal(got.Body.Bytes(), imageBody.Bytes()) {
			t.Fatalf("authorized image response: %d", got.Code)
		}
		var storageKey string
		var width, height int
		err := pool.QueryRow(ctx, "SELECT storage_key,width,height FROM canvas_assets WHERE canvas_id=$1 AND file_id=$2", imageCanvas, file).
			Scan(&storageKey, &width, &height)
		if err != nil || width != 8 || height != 12 || storageKey == "" {
			t.Fatalf("asset metadata %dx%d: %v", width, height, err)
		}
		stored, err := assetStore.GetObject(ctx, storageKey)
		if err != nil || bytes.Equal(stored, imageBody.Bytes()) {
			t.Fatalf("expected encrypted object: %v", err)
		}
		nameBody := `{"name":"Image checkpoint","expectedRevision":2,"mutationId":"` + uuid.NewString() + `"}`
		checkpoint := request("POST", imagePath+"/versions", staleFree, nameBody, 200, "").Data.Version.ID
		versionAsset := imagePath + "/versions/" + checkpoint + "/assets/" + file
		request("DELETE", imagePath+"?expectedRevision=2&mutationId="+uuid.NewString(), staleFree, "", 200, "")
		decode(do(router, "GET", assetPath, staleFree, "", ""), 404, "NOT_FOUND")
		recovered := do(router, "GET", versionAsset, staleFree, "", "")
		if recovered.Code != 200 || !bytes.Equal(recovered.Body.Bytes(), imageBody.Bytes()) {
			t.Fatalf("checkpoint image did not survive soft delete: %d", recovered.Code)
		}
		decode(do(router, "GET", versionAsset, outsider, "", ""), 404, "NOT_FOUND")
		exec("DELETE FROM drawings WHERE id=$1 AND user_id=$2", imageCanvas, owner)
		var queued bool
		err = pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM canvas_asset_object_cleanup WHERE storage_key=$1 AND eligible_at <= now())", storageKey).Scan(&queued)
		if err != nil || !queued {
			t.Fatalf("permanent deletion did not enqueue the object: %v", err)
		}
	})
	var ciphertext, versionCiphertext, versionLabel string
	if err := pool.QueryRow(ctx, "SELECT d.elements_encrypted, v.elements_encrypted, v.label FROM drawings d JOIN drawing_versions v ON d.id = v.drawing_id WHERE d.id=$1", id).
		Scan(&ciphertext, &versionCiphertext, &versionLabel); err != nil {
		t.Fatal(err)
	}
	if ciphertext == versionCiphertext || strings.Contains(ciphertext+versionCiphertext, "encrypted-marker") || versionLabel != "Created" {
		t.Fatal("drawing and create snapshot must use different authenticated ciphertext")
	}
	opened := request("GET", path, staleFree, "", 200, "")
	if string(opened.Data.Payload) != scene {
		t.Fatalf("open changed scene: %s", opened.Data.Payload)
	}
	if strings.Contains(logs.String(), "encrypted-marker") {
		t.Fatal("scene leaked into request logs")
	}

	decode(do(router, "POST", "", staleFree, "text/plain", "{}"), 415, "UNSUPPORTED_MEDIA_TYPE")
	request("POST", "", staleFree, "{} {}", 400, "BAD_REQUEST")
	request("POST", "", staleFree, `{"userId":"forged"}`, 400, "BAD_REQUEST")
	request("POST", "", staleFree, strings.Repeat(" ", 1_300_001), 413, "CANVAS_PAYLOAD_TOO_LARGE")
	request("PUT", path, staleFree, save(1, uuid.NewString(), `{"version":1,"elements":[],"notes":null}`), 422, "CANVAS_VALIDATION")

	writes := []string{
		save(1, uuid.NewString(), scene2),
		save(1, uuid.NewString(), strings.Replace(scene, "encrypted-marker-", "third-edit-", 1)),
	}
	results := make(chan struct {
		index int
		rec   *httptest.ResponseRecorder
	}, 2)
	for i, body := range writes {
		go func() {
			results <- struct {
				index int
				rec   *httptest.ResponseRecorder
			}{i, do(router, "PUT", path, staleFree, "application/json", body)}
		}()
	}
	winner := -1
	var winning canvasTestResponse
	conflicts := 0
	for range writes {
		result := <-results
		if result.rec.Code == 200 {
			winner, winning = result.index, decode(result.rec, 200, "")
		} else {
			out := decode(result.rec, 409, "CANVAS_REVISION_CONFLICT")
			if out.Error.Details["revision"] != 2 {
				t.Fatalf("unexpected conflict: %+v", out.Error)
			}
			conflicts++
		}
	}
	if winner < 0 || conflicts != 1 || winning.Data.Canvas.Revision != 2 || winning.Data.Canvas.Title != first.Data.Canvas.Title {
		t.Fatal("concurrent save did not produce one winner and preserve title")
	}
	if repeat := request("PUT", path, staleFree, writes[winner], 200, ""); repeat.Data.Canvas != winning.Data.Canvas {
		t.Fatal("save replay advanced metadata")
	}
	request("PUT", path, staleFree, strings.Replace(writes[winner], "-edit-", "-changed-", 1), 409, "CANVAS_MUTATION_CONFLICT")
	versionCount := func(want int) {
		t.Helper()
		var count int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM drawing_versions WHERE drawing_id=$1", id).Scan(&count); err != nil || count != want {
			t.Fatalf("versions = %d, want %d (%v)", count, want, err)
		}
	}
	versionCount(1)
	exec("UPDATE drawing_versions SET created_at=clock_timestamp() - interval '6 minutes' WHERE drawing_id=$1", id)
	// Force only this drawing's autosave snapshot insert to fail.
	constraint := "canvas_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	exec("ALTER TABLE drawing_versions ADD CONSTRAINT " + constraint + " CHECK (reason <> 'autosave' OR drawing_id <> '" + id + "') NOT VALID")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "ALTER TABLE drawing_versions DROP CONSTRAINT IF EXISTS "+constraint)
	})
	body := save(2, uuid.NewString(), scene)
	request("PUT", path, staleFree, body, 500, "INTERNAL_SERVER_ERROR")
	versionCount(1)
	if after := request("GET", path, staleFree, "", 200, ""); after.Data.Canvas != winning.Data.Canvas {
		t.Fatal("failed snapshot did not roll back the canvas")
	}
	exec("ALTER TABLE drawing_versions DROP CONSTRAINT " + constraint)
	request("PUT", path, staleFree, body, 200, "")
	versionCount(2)
	request("PUT", path, staleFree, writes[winner], 409, "CANVAS_REVISION_CONFLICT")

	// Block the canvas lock so the save holds the account lock while the downgrade starts.
	blockedByDrawing, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blockedByDrawing.Rollback(context.Background())
	if _, err := blockedByDrawing.Exec(ctx, "SELECT id FROM drawings WHERE id = $1 FOR UPDATE", id); err != nil {
		t.Fatal(err)
	}
	waitForSQLLock := func(pattern string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			var waiting bool
			if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
				WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE $1)`, pattern).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("transaction did not wait on the expected lock: %s", pattern)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	inFlight := make(chan *httptest.ResponseRecorder, 1)
	nextWrite := save(3, uuid.NewString(), scene2)
	go func() { inFlight <- do(router, "PUT", path, staleFree, "application/json", nextWrite) }()
	waitForSQLLock("SELECT id, user_id,%FOR UPDATE")
	downgraded := make(chan error, 1)
	go func() {
		_, err := pool.Exec(ctx, "UPDATE users SET subscription_status='canceled' WHERE id=$1 /* canvas_test_downgrade */", owner)
		downgraded <- err
	}()
	waitForSQLLock("UPDATE users%canvas_test_downgrade%")
	if err := blockedByDrawing.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if result := decode(<-inFlight, 200, ""); result.Data.Canvas.Revision != 4 {
		t.Fatal("the save that acquired the entitlement lock first did not commit")
	}
	if err := <-downgraded; err != nil {
		t.Fatal(err)
	}
	request("PUT", path, staleFree, save(4, uuid.NewString(), scene), 402, "PLUS_REQUIRED")
	exec("UPDATE users SET subscription_status='active' WHERE id=$1", owner)

	second := uuid.NewString()
	request("POST", "", staleFree, create(second, uuid.NewString(), "Alpha only", scene), 201, "")
	if list := request("GET", "?q=%25_", staleFree, "", 200, ""); len(list.Data.Items) != 1 || list.Data.Items[0].ID != id {
		t.Fatal("search did not use literal pattern characters")
	}
	exec("UPDATE drawings SET updated_at=transaction_timestamp() WHERE id IN ($1,$2)", id, second)
	head := request("GET", "?limit=1", staleFree, "", 200, "")
	if len(head.Data.Items) != 1 || head.Data.NextCursor == nil {
		t.Fatal("missing first page or cursor")
	}
	tail := request("GET", "?limit=1&cursor="+url.QueryEscape(*head.Data.NextCursor), staleFree, "", 200, "")
	if len(tail.Data.Items) != 1 || tail.Data.Items[0].ID == head.Data.Items[0].ID || tail.Data.NextCursor != nil ||
		head.Data.Items[0].ID < tail.Data.Items[0].ID {
		t.Fatal("keyset order does not break timestamp ties by descending ID")
	}
	request("GET", "?cursor="+url.QueryEscape(*head.Data.NextCursor), outsider, "", 400, "BAD_REQUEST")
	request("GET", "?q=another&cursor="+url.QueryEscape(*head.Data.NextCursor), staleFree, "", 400, "BAD_REQUEST")
	request("GET", "?limit=101", staleFree, "", 400, "BAD_REQUEST")
	request("GET", "?cursor=invalid", staleFree, "", 400, "BAD_REQUEST")
	exec("UPDATE drawings SET updated_at = clock_timestamp() - interval '73 hours' WHERE id=$1", second)
	exec("UPDATE drawings SET updated_at = clock_timestamp() - interval '71 hours' WHERE id=$1", id)
	if list := request("GET", "?filter=recent", staleFree, "", 200, ""); len(list.Data.Items) != 1 || list.Data.Items[0].ID != id {
		t.Fatal("recent did not use the three-day window")
	}
	secondPath := "/" + second
	renameID := uuid.NewString()
	renameBody := `{"title":" Renamed sketch ","expectedRevision":1,"mutationId":"` + renameID + `"}`
	var before string
	if err := pool.QueryRow(ctx, "SELECT elements_encrypted FROM drawings WHERE id=$1", second).Scan(&before); err != nil {
		t.Fatal(err)
	}
	request("PATCH", secondPath+"/rename", outsider, renameBody, 404, "NOT_FOUND")
	request("PATCH", secondPath+"/rename", staleFree, strings.Replace(renameBody, " Renamed sketch ", "", 1), 422, "CANVAS_VALIDATION")
	renamed := request("PATCH", secondPath+"/rename", staleFree, renameBody, 200, "").Data.Canvas
	if renamed.Title != "Renamed sketch" || renamed.Revision != 2 {
		t.Fatalf("bad rename acknowledgment: %+v", renamed)
	}
	if request("PATCH", secondPath+"/rename", staleFree, renameBody, 200, "").Data.Canvas != renamed {
		t.Fatal("rename replay changed its acknowledgment")
	}
	request("PATCH", secondPath+"/rename", staleFree, strings.Replace(renameBody, "Renamed sketch", "Another name", 1), 409, "CANVAS_MUTATION_CONFLICT")
	var after string
	var payloadRevision int
	if err := pool.QueryRow(ctx, "SELECT elements_encrypted,payload_revision FROM drawings WHERE id=$1", second).Scan(&after, &payloadRevision); err != nil || after != before || payloadRevision != 1 {
		t.Fatalf("rename rewrote the cipher or payload revision: %v", err)
	}
	deleteID := uuid.NewString()
	deletePath := secondPath + "?expectedRevision=2&mutationId=" + deleteID
	request("DELETE", deletePath+"&expectedRevision=1", staleFree, "", 400, "BAD_REQUEST")
	request("DELETE", deletePath, outsider, "", 404, "NOT_FOUND")
	request("DELETE", strings.Replace(deletePath, "Revision=2", "Revision=1", 1), staleFree, "", 409, "CANVAS_REVISION_CONFLICT")
	firstDelete := do(router, "DELETE", deletePath, staleFree, "", "")
	decode(firstDelete, 200, "")
	replayDelete := do(router, "DELETE", deletePath, staleFree, "", "")
	decode(replayDelete, 200, "")
	if firstDelete.Body.String() != replayDelete.Body.String() {
		t.Fatal("delete replay changed its receipt")
	}
	request("DELETE", strings.Replace(deletePath, deleteID, uuid.NewString(), 1), staleFree, "", 404, "NOT_FOUND")
	request("PATCH", secondPath+"/rename", staleFree, renameBody, 404, "NOT_FOUND")
	request("GET", "/"+second, staleFree, "", 404, "NOT_FOUND")
	request("PUT", "/"+second, staleFree, save(3, uuid.NewString(), scene), 404, "NOT_FOUND")
	var snapshotCount, retainedCount int
	if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE reason='delete' AND source_revision=2
		AND title='Renamed sketch' AND elements_encrypted IS NOT NULL) FROM drawing_versions WHERE drawing_id=$1`, second).
		Scan(&snapshotCount, &retainedCount); err != nil || snapshotCount != 3 || retainedCount != 1 {
		t.Fatalf("expected one create, rename, and recovery snapshot: %d %d %v", snapshotCount, retainedCount, err)
	}
	if trash := request("GET", "/trash", staleFree, "", 200, ""); len(trash.Data.Items) != 1 || trash.Data.Items[0].ID != second {
		t.Fatal("tombstone was not present in the owner's trash")
	}
	if trash := request("GET", "/trash", outsider, "", 200, ""); len(trash.Data.Items) != 0 {
		t.Fatal("tombstone crossed an account boundary")
	}
	request("GET", secondPath+"/versions", outsider, "", 404, "NOT_FOUND")
	history := request("GET", secondPath+"/versions", staleFree, "", 200, "")
	if len(history.Data.Items) != 3 {
		t.Fatal("deleted canvas history is incomplete")
	}
	version := history.Data.Items[0].ID
	checkpointPath := secondPath + "/versions/" + version
	preview := request("GET", checkpointPath, staleFree, "", 200, "")
	if string(preview.Data.Payload) != scene {
		t.Fatal("read-only preview did not return the selected checkpoint")
	}
	request("GET", checkpointPath, outsider, "", 404, "NOT_FOUND")
	request("GET", path+"/versions/"+version, staleFree, "", 404, "NOT_FOUND")
	firstHistory := request("GET", secondPath+"/versions?limit=1", staleFree, "", 200, "")
	if len(firstHistory.Data.Items) != 1 || firstHistory.Data.NextCursor == nil {
		t.Fatal("missing history cursor")
	}
	older := request("GET", secondPath+"/versions?cursor="+*firstHistory.Data.NextCursor, staleFree, "", 200, "")
	if len(older.Data.Items) != 2 || older.Data.Items[0].ID == version {
		t.Fatal("history cursor repeated a checkpoint")
	}
	request("GET", path+"/versions?cursor="+*firstHistory.Data.NextCursor, staleFree, "", 404, "NOT_FOUND")
	restorePath := secondPath + "/versions/" + version + "/restore"
	restoreBody := func(revision int, mutation string) string {
		return fmt.Sprintf(`{"expectedRevision":%d,"mutationId":"%s"}`, revision, mutation)
	}
	restoreID := uuid.NewString()
	request("POST", restorePath, outsider, restoreBody(3, restoreID), 404, "NOT_FOUND")
	request("POST", restorePath, staleFree, restoreBody(2, restoreID), 409, "CANVAS_REVISION_CONFLICT")
	request("POST", path+"/versions/"+version+"/restore", staleFree, restoreBody(4, restoreID), 404, "NOT_FOUND")
	recovered := request("POST", restorePath, staleFree, restoreBody(3, restoreID), 200, "")
	if recovered.Data.Canvas.ID != second || recovered.Data.Canvas.Revision != 4 || recovered.Data.Canvas.Title != "Renamed sketch" || string(recovered.Data.Payload) != scene {
		t.Fatalf("unexpected recovery acknowledgment: %+v", recovered.Data.Canvas)
	}
	recoverReplay := request("POST", restorePath, staleFree, restoreBody(3, restoreID), 200, "")
	if recoverReplay.Data.Canvas != recovered.Data.Canvas || string(recoverReplay.Data.Payload) != string(recovered.Data.Payload) {
		t.Fatal("restore replay changed the original acknowledgment")
	}
	request("PUT", secondPath, staleFree, save(4, uuid.NewString(), scene2), 200, "")
	request("POST", restorePath, staleFree, restoreBody(5, uuid.NewString()), 200, "")
	var checkpointID string
	if err := pool.QueryRow(ctx, "SELECT id FROM drawing_versions WHERE drawing_id=$1 AND reason='before_restore' AND source_revision=5", second).Scan(&checkpointID); err != nil {
		t.Fatal("restore did not preserve the last live scene", err)
	}
	undo := request("POST", secondPath+"/versions/"+checkpointID+"/restore", staleFree, restoreBody(6, uuid.NewString()), 200, "")
	if string(undo.Data.Payload) != scene2 {
		t.Fatal("checkpoint did not contain the last live scene")
	}
	exec("UPDATE drawing_versions SET elements_encrypted='bad' WHERE id=$1", version)
	request("GET", checkpointPath, staleFree, "", 500, "INTERNAL_SERVER_ERROR")
	request("POST", restorePath, staleFree, restoreBody(7, uuid.NewString()), 500, "INTERNAL_SERVER_ERROR")
	if opened := request("GET", secondPath, staleFree, "", 200, ""); opened.Data.Canvas.Revision != 7 {
		t.Fatal("corrupted checkpoint advanced the live revision")
	}

	markdownCanvas := uuid.NewString()
	markdownPath := "/" + markdownCanvas
	markdownScene := `{"version":1,"elements":[],"notes":[{"id":"markdown","text":"## Design\n\n- **Keep this**\n- ` + "\x60cache-key\x60" + `","onCanvas":false}]}`
	richScene := `{"version":1,"elements":[],"notes":[{"id":"markdown","text":"<h2>Design</h2><ul><li><strong>Keep this</strong></li><li><code>cache-key</code></li></ul>","onCanvas":false}]}`
	request("POST", "", staleFree, create(markdownCanvas, uuid.NewString(), "Notes history", scene), 201, "")
	request("PUT", markdownPath, staleFree, save(1, uuid.NewString(), richScene), 200, "")
	request("PUT", markdownPath, staleFree, save(2, uuid.NewString(), markdownScene), 200, "")
	if recent := request("GET", markdownPath+"/versions", staleFree, "", 200, ""); len(recent.Data.Items) != 1 {
		t.Fatal("rapid saves created standalone snapshots")
	}
	keys, err := cfg.Crypto.CanvasKeyring()
	if err != nil {
		t.Fatal(err)
	}
	worker := canvasApp.NewService(canvasRepo.NewRepository(pool), keys)
	exec("UPDATE drawings SET checkpoint_due_at=clock_timestamp() - interval '1 second' WHERE id=$1", markdownCanvas)
	workers := make(chan error, 2)
	for range 2 {
		go func() { workers <- worker.CheckpointIdleCanvases(ctx) }()
	}
	for range 2 {
		if err := <-workers; err != nil {
			t.Fatal(err)
		}
	}
	grouped := request("GET", markdownPath+"/versions", staleFree, "", 200, "")
	if len(grouped.Data.Items) != 2 {
		t.Fatal("idle saves did not produce exactly one checkpoint")
	}
	idlePreview := request("GET", markdownPath+"/versions/"+grouped.Data.Items[0].ID, staleFree, "", 200, "")
	if string(idlePreview.Data.Payload) != markdownScene {
		t.Fatal("idle checkpoint did not retain Markdown source")
	}
	request("PUT", markdownPath, staleFree, save(3, uuid.NewString(), richScene), 200, "")
	nameBody := fmt.Sprintf(`{"expectedRevision":4,"mutationId":"%s","name":"Architecture review"}`, uuid.NewString())
	request("POST", markdownPath+"/versions", outsider, nameBody, 404, "NOT_FOUND")
	named := request("POST", markdownPath+"/versions", staleFree, nameBody, 200, "").Data.Version
	if named.Label != "Architecture review" || named.SourceRevision != 4 {
		t.Fatal("named version metadata is incorrect")
	}
	if replay := request("POST", markdownPath+"/versions", staleFree, nameBody, 200, "").Data.Version; replay != named {
		t.Fatal("named checkpoint retry created a second version")
	}
	var richPreview struct{ Notes []struct{ Text string } }
	if got := request("GET", markdownPath+"/versions/"+named.ID, staleFree, "", 200, ""); json.Unmarshal(got.Data.Payload, &richPreview) != nil ||
		len(richPreview.Notes) != 1 || !strings.Contains(richPreview.Notes[0].Text, "<strong>Keep this</strong>") {
		t.Fatal("named checkpoint did not retain note formatting")
	}
	notesRestore := request("POST", markdownPath+"/versions/"+grouped.Data.Items[0].ID+"/restore", staleFree, restoreBody(4, uuid.NewString()), 200, "")
	if string(notesRestore.Data.Payload) != markdownScene {
		t.Fatal("restoring a grouped checkpoint did not restore the notes")
	}
	exec("UPDATE drawings SET elements_encrypted=$2 WHERE id=$1", id, versionCiphertext)
	request("GET", path, staleFree, "", 500, "INTERNAL_SERVER_ERROR")

	verifyTeamCanvas := func() {
		teamRouter := NewRouter(deps)
		teamRequest := func(method, path, token, body string, status int, code string) canvasTestResponse {
			t.Helper()
			return decode(do(teamRouter, method, path, token, "application/json", body), status, code)
		}
		memberID, memberToken := account(false)
		adminID, adminToken := account(false)
		team, otherTeam := uuid.NewString(), uuid.NewString()
		shared, private, otherFolder := uuid.NewString(), uuid.NewString(), uuid.NewString()
		exec("INSERT INTO workspaces (id,name,owner_id) VALUES ($1,'Canvas test',$3),($2,'Other team',$3)", team, otherTeam, owner)
		t.Cleanup(func() {
			if _, err := pool.Exec(context.Background(), "DELETE FROM drawings WHERE user_id=$1 AND workspace_id IN ($2,$3)", owner, team, otherTeam); err != nil {
				t.Error(err)
			}
			if _, err := pool.Exec(context.Background(), "DELETE FROM workspaces WHERE owner_id=$1 AND id IN ($2,$3)", owner, team, otherTeam); err != nil {
				t.Error(err)
			}
		})
		exec("INSERT INTO workspace_members (workspace_id,user_id,role) VALUES ($1,$2,'member'),($1,$3,'admin')", team, memberID, adminID)
		exec(`INSERT INTO folders (id,workspace_id,name,visibility,created_by) VALUES
		 ($1,$4,'Shared','public',$6),($2,$4,'Private','private',$6),($3,$5,'Other','public',$6)`, shared, private, otherFolder, team, otherTeam, owner)
		putCanvas := func(title, folder, visibility string) string {
			canvasID := uuid.NewString()
			teamRequest("POST", "", staleFree, create(canvasID, uuid.NewString(), title, markdownScene), 201, "")
			exec(`UPDATE drawings SET workspace_id=$2,folder_id=$3,visibility=$4,folder_visibility=$4,
			 private_member_ids=jsonb_build_array($5::text) WHERE id=$1`, canvasID, team, folder, visibility, memberID)
			return canvasID
		}
		publicID := putCanvas("Shared planning", shared, "public")
		secondID := putCanvas("Shared architecture", shared, "public")
		privateID := putCanvas("Private planning", private, "public")
		legacyPrivateID := putCanvas("Private legacy flags", shared, "private")
		mismatchedID := putCanvas("Mismatched workspace", otherFolder, "public")
		teamPath := "/workspaces/" + team
		otherPath := "/workspaces/" + otherTeam
		// A normal workspace canvas must not expose the former implicit live session.
		for _, token := range []string{staleFree, memberToken} {
			if rec := do(teamRouter, "POST", teamPath+"/"+publicID+"/live/ticket", token, "", ""); rec.Code != http.StatusNotFound {
				t.Fatalf("former canvas-scoped ticket route returned %d", rec.Code)
			}
		}
		upgrade := httptest.NewRequest("GET", "/api/v1/canvas-live/"+team+"/"+publicID, nil)
		upgrade.Header.Set("Authorization", "Bearer "+memberToken)
		upgrade.Header.Set("Connection", "Upgrade")
		upgrade.Header.Set("Upgrade", "websocket")
		recorder := httptest.NewRecorder()
		teamRouter.ServeHTTP(recorder, upgrade)
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("former canvas-scoped WebSocket route returned %d", recorder.Code)
		}
		newID := uuid.NewString()
		teamCreate := func(folder string) string {
			return fmt.Sprintf(`{"id":%q,"mutationId":%q,"title":"Team cloud fixture","workspaceId":%q,"folderId":%q,"payload":%s}`,
				newID, uuid.NewString(), team, folder, markdownScene)
		}
		privateBody := teamCreate(private)
		teamRequest("POST", teamPath, memberToken, privateBody, 404, "NOT_FOUND")
		teamRequest("POST", teamPath, adminToken, privateBody, 404, "NOT_FOUND")
		teamRequest("POST", teamPath, staleFree, teamCreate(otherFolder), 404, "NOT_FOUND")
		teamRequest("POST", otherPath, staleFree, privateBody, 422, "CANVAS_VALIDATION")
		teamRequest("POST", teamPath, staleFree, privateBody, 201, "")
		teamRequest("POST", teamPath, staleFree, privateBody, 201, "")
		teamRequest("GET", teamPath+"/"+newID, memberToken, "", 404, "NOT_FOUND")
		teamSaveBody := save(1, uuid.NewString(), richScene)
		teamRequest("PUT", teamPath+"/"+newID, memberToken, teamSaveBody, 404, "NOT_FOUND")
		teamRequest("PUT", otherPath+"/"+newID, staleFree, teamSaveBody, 404, "NOT_FOUND")
		teamRequest("PUT", teamPath+"/"+newID, staleFree, teamSaveBody, 200, "")
		teamRequest("PUT", teamPath+"/"+newID, staleFree, teamSaveBody, 200, "")
		teamRequest("PUT", teamPath+"/"+newID, staleFree, save(1, uuid.NewString(), scene), 409, "CANVAS_REVISION_CONFLICT")
		var teamScene struct{ Notes []struct{ Text string } }
		gotTeam := teamRequest("GET", teamPath+"/"+newID, staleFree, "", 200, "")
		if json.Unmarshal(gotTeam.Data.Payload, &teamScene) != nil || len(teamScene.Notes) != 1 ||
			!strings.Contains(teamScene.Notes[0].Text, "<strong>Keep this</strong>") || gotTeam.Data.Canvas.Revision != 2 {
			t.Fatal("team autosave did not retain the canvas and Markdown notes")
		}
		exec("UPDATE users SET subscription_status='canceled' WHERE id=$1", owner)
		teamRequest("PUT", teamPath+"/"+newID, staleFree, save(2, uuid.NewString(), scene), 402, "WORKSPACE_PLUS_REQUIRED")
		teamRequest("GET", teamPath+"/"+newID, staleFree, "", 200, "")
		exec("UPDATE users SET subscription_status='trialing' WHERE id=$1", owner)
		teamDelete := "?expectedRevision=2&mutationId=" + uuid.NewString()
		teamRequest("DELETE", teamPath+"/"+newID+teamDelete, memberToken, "", 404, "NOT_FOUND")
		teamRequest("DELETE", teamPath+"/"+newID+teamDelete, adminToken, "", 404, "NOT_FOUND")
		teamRequest("DELETE", otherPath+"/"+newID+teamDelete, staleFree, "", 404, "NOT_FOUND")
		teamRequest("DELETE", teamPath+"/"+newID+strings.Replace(teamDelete, "Revision=2", "Revision=1", 1), staleFree, "", 409, "CANVAS_REVISION_CONFLICT")
		teamRequest("DELETE", teamPath+"/"+newID+teamDelete, staleFree, "", 200, "")
		teamRequest("DELETE", teamPath+"/"+newID+teamDelete, staleFree, "", 200, "")
		feed := func(token string) []workspaceDomain.Activity {
			t.Helper()
			req := httptest.NewRequest("GET", "/api/v1"+teamPath+"/activity", nil)
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			teamRouter.ServeHTTP(rec, req)
			var out struct {
				Data struct{ Items []workspaceDomain.Activity }
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != 200 {
				t.Fatalf("activity request failed: %d (%v)", rec.Code, err)
			}
			return out.Data.Items
		}
		var privateEvents []string
		for _, event := range feed(staleFree) {
			if event.TargetID == newID {
				privateEvents = append(privateEvents, event.Type)
			}
		}
		if strings.Join(privateEvents, ",") != "canvas_deleted,canvas_updated,canvas_created" {
			t.Fatalf("private events missing or duplicated: %v", privateEvents)
		}
		if got := feed(memberToken); len(got) != 0 {
			t.Fatalf("private activity leaked to the member: %v", got)
		}
		rollbackID := uuid.NewString()
		constraint := "activity_test_" + strings.ReplaceAll(rollbackID, "-", "")
		exec("ALTER TABLE workspace_activities ADD CONSTRAINT " + constraint + " CHECK (drawing_id <> '" + rollbackID + "') NOT VALID")
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), "ALTER TABLE workspace_activities DROP CONSTRAINT IF EXISTS "+constraint)
		})
		teamRequest("POST", teamPath, staleFree, strings.Replace(privateBody, newID, rollbackID, 1), 500, "INTERNAL_SERVER_ERROR")
		teamRequest("GET", teamPath+"/"+rollbackID, staleFree, "", 404, "NOT_FOUND")
		exec("ALTER TABLE workspace_activities DROP CONSTRAINT " + constraint)
		sharedActivityID := uuid.NewString()
		sharedBody := strings.Replace(strings.Replace(privateBody, newID, sharedActivityID, 1), private, shared, 1)
		teamRequest("POST", teamPath, staleFree, sharedBody, 201, "")
		teamRequest("PUT", teamPath+"/"+sharedActivityID, staleFree, save(1, uuid.NewString(), markdownScene), 200, "")
		// Save the same normalized scene a second time before any real edits.
		teamRequest("PUT", teamPath+"/"+sharedActivityID, staleFree, save(2, uuid.NewString(), markdownScene), 200, "")
		if got := feed(memberToken); len(got) != 1 || got[0].Type != "canvas_created" {
			t.Fatalf("unchanged saves produced activity: %v", got)
		}
		teamRequest("PUT", teamPath+"/"+sharedActivityID, staleFree, save(3, uuid.NewString(), scene), 200, "")
		teamRequest("PUT", teamPath+"/"+sharedActivityID, staleFree, save(4, uuid.NewString(), scene2), 200, "")
		if got := feed(memberToken); len(got) != 2 || got[0].Type != "canvas_updated" || got[1].Type != "canvas_created" {
			t.Fatalf("expected one shared update in the autosave window: %v", got)
		}
		exec("UPDATE workspace_activities SET created_at=statement_timestamp()-interval '65 seconds' WHERE drawing_id=$1 AND type='canvas_updated'", sharedActivityID)
		teamRequest("PUT", teamPath+"/"+sharedActivityID, staleFree, save(5, uuid.NewString(), richScene), 200, "")
		teamRequest("DELETE", teamPath+"/"+sharedActivityID+"?expectedRevision=6&mutationId="+uuid.NewString(), staleFree, "", 200, "")
		if got := feed(memberToken); len(got) != 4 || got[0].Type != "canvas_deleted" {
			t.Fatalf("shared delete or later edit missing from the feed: %v", got)
		}
		exec("UPDATE folders SET visibility='private' WHERE id=$1", shared)
		if got := feed(memberToken); len(got) != 0 {
			t.Fatalf("former shared canvas events were visible after folder privacy changed: %v", got)
		}
		exec("UPDATE folders SET visibility='public' WHERE id=$1", shared)
		teamRequest("GET", teamPath+"/"+newID, staleFree, "", 404, "NOT_FOUND")
		teamRequest("PUT", teamPath+"/"+newID, staleFree, save(3, uuid.NewString(), scene), 404, "NOT_FOUND")
		if got := teamRequest("GET", teamPath+"?q=Team+cloud+fixture", staleFree, "", 200, ""); len(got.Data.Items) != 0 {
			t.Fatal("deleted team canvas remained in the workspace")
		}
		var retained bool
		if err := pool.QueryRow(ctx, `SELECT revision=3 AND payload_revision=2 AND deleted_at IS NOT NULL
		 AND elements_encrypted IS NOT NULL AND workspace_id=$2 AND folder_id=$3 FROM drawings WHERE id=$1`, newID, team, private).Scan(&retained); err != nil || !retained {
			t.Fatalf("team delete did not retain the scoped encrypted row: %t (%v)", retained, err)
		}
		historyPath := teamPath + "/" + newID + "/versions"
		history := teamRequest("GET", historyPath, staleFree, "", 200, "")
		if len(history.Data.Items) != 2 {
			t.Fatalf("expected creation and deletion checkpoints, got %+v", history.Data.Items)
		}
		marshalScene := func(payload string) []byte {
			t.Helper()
			encoded, err := json.Marshal(json.RawMessage(payload))
			if err != nil {
				t.Fatal(err)
			}
			return encoded
		}
		deletion := historyPath + "/" + history.Data.Items[0].ID
		if got := teamRequest("GET", deletion, staleFree, "", 200, ""); !bytes.Equal(got.Data.Payload, marshalScene(richScene)) {
			t.Fatal("deletion checkpoint did not include the saved canvas and notes")
		}
		if trash := teamRequest("GET", teamPath+"/trash?folder="+private, staleFree, "", 200, ""); len(trash.Data.Items) != 1 || trash.Data.Items[0].ID != newID {
			t.Fatal("owner trash did not show the deleted team canvas")
		}
		exec("UPDATE users SET subscription_tier='Plus',subscription_status='active' WHERE id=$1", memberID)
		teamRequest("GET", historyPath, memberToken, "", 404, "NOT_FOUND")
		teamRequest("GET", teamPath+"/trash", memberToken, "", 404, "NOT_FOUND")
		teamRequest("GET", deletion, memberToken, "", 404, "NOT_FOUND")
		teamRequest("GET", strings.Replace(deletion, team, otherTeam, 1), staleFree, "", 404, "NOT_FOUND")
		teamRequest("GET", strings.Replace(deletion, newID, publicID, 1), staleFree, "", 404, "NOT_FOUND")
		recovery := restoreBody(3, uuid.NewString())
		teamRequest("POST", deletion+"/restore", memberToken, recovery, 404, "NOT_FOUND")
		checkRestored := func(result canvasTestResponse, payload string) {
			t.Helper()
			if result.Data.Canvas.ID != newID || result.Data.Canvas.FolderID != private || !bytes.Equal(result.Data.Payload, marshalScene(payload)) {
				t.Fatal("recovery did not preserve the original canvas ID, folder and notes")
			}
		}
		checkRestored(teamRequest("POST", deletion+"/restore", staleFree, recovery, 200, ""), richScene)
		checkRestored(teamRequest("POST", deletion+"/restore", staleFree, recovery, 200, ""), richScene)
		teamRequest("PUT", teamPath+"/"+newID, staleFree, save(4, uuid.NewString(), markdownScene), 200, "")
		exec("UPDATE drawings SET checkpoint_due_at=clock_timestamp()-interval '1 second' WHERE id=$1", newID)
		if err := worker.CheckpointIdleCanvases(ctx); err != nil {
			t.Fatal(err)
		}
		grouped := teamRequest("GET", historyPath, staleFree, "", 200, "")
		if len(grouped.Data.Items) != 4 {
			t.Fatalf("expected one new grouped team checkpoint, got %+v", grouped.Data.Items)
		}
		if got := teamRequest("GET", historyPath+"/"+grouped.Data.Items[0].ID, staleFree, "", 200, ""); string(got.Data.Payload) != markdownScene {
			t.Fatal("grouped team checkpoint did not contain the new notes")
		}
		teamRequest("DELETE", teamPath+"/"+newID+"?expectedRevision=5&mutationId="+uuid.NewString(), staleFree, "", 200, "")
		exec("DELETE FROM drawing_versions WHERE drawing_id=$1 AND workspace_id=$2", newID, team)
		legacy := teamRequest("GET", historyPath, staleFree, "", 200, "")
		if len(legacy.Data.Items) != 1 || legacy.Data.Items[0].ID != "retained" {
			t.Fatal("legacy tombstone did not expose a retained checkpoint")
		}
		checkRestored(teamRequest("POST", historyPath+"/retained/restore", staleFree, restoreBody(6, uuid.NewString()), 200, ""), markdownScene)
		teamRequest("GET", teamPath, "", "", 401, "UNAUTHORIZED")
		teamRequest("GET", teamPath, guest, "", 404, "NOT_FOUND")
		teamRequest("GET", teamPath, outsider, "", 404, "NOT_FOUND")
		teamRequest("GET", teamPath+"?folder="+otherFolder, staleFree, "", 404, "NOT_FOUND")
		teamRequest("GET", teamPath+"?folder="+private, adminToken, "", 404, "NOT_FOUND")
		teamRequest("GET", teamPath+"/"+mismatchedID, staleFree, "", 404, "NOT_FOUND")
		teamRequest("GET", otherPath+"/"+mismatchedID, staleFree, "", 404, "NOT_FOUND")
		teamRequest("GET", otherPath+"/"+publicID, staleFree, "", 404, "NOT_FOUND")
		teamRequest("GET", teamPath+"/"+privateID, memberToken, "", 404, "NOT_FOUND")
		teamRequest("GET", teamPath+"/"+legacyPrivateID, memberToken, "", 404, "NOT_FOUND")
		teamRequest("GET", "/"+publicID, staleFree, "", 404, "NOT_FOUND")
		teamRequest("PUT", "/"+publicID, staleFree, save(1, uuid.NewString(), scene), 404, "NOT_FOUND")
		teamRequest("GET", "/"+publicID+"/versions", staleFree, "", 404, "NOT_FOUND")
		if got := teamRequest("GET", teamPath+"/"+publicID, memberToken, "", 200, ""); string(got.Data.Payload) != markdownScene {
			t.Fatal("member did not receive the authorized canvas scene")
		}
		teamRequest("GET", teamPath+"/"+publicID, adminToken, "", 200, "")
		teamRequest("GET", teamPath+"/"+privateID, staleFree, "", 200, "")
		exec("UPDATE drawings SET updated_at=transaction_timestamp() WHERE id IN ($1,$2)", publicID, secondID)
		head := teamRequest("GET", teamPath+"?limit=1", memberToken, "", 200, "")
		if len(head.Data.Items) != 1 || head.Data.NextCursor == nil {
			t.Fatalf("expected a paginated member result, got %+v", head)
		}
		cursor := url.QueryEscape(*head.Data.NextCursor)
		tail := teamRequest("GET", teamPath+"?cursor="+cursor, memberToken, "", 200, "")
		if len(tail.Data.Items) != 1 || tail.Data.Items[0].ID == head.Data.Items[0].ID || tail.Data.NextCursor != nil {
			t.Fatalf("team pagination exposed hidden rows or lost a timestamp tie: %+v", tail)
		}
		teamRequest("GET", teamPath+"?folder="+shared+"&cursor="+cursor, memberToken, "", 400, "BAD_REQUEST")
		if found := teamRequest("GET", teamPath+"?q=Private", memberToken, "", 200, ""); len(found.Data.Items) != 0 {
			t.Fatal("member search matched a private canvas")
		}
		exec("UPDATE folders SET visibility='private' WHERE id=$1", shared)
		teamRequest("GET", teamPath+"/"+publicID, memberToken, "", 404, "NOT_FOUND")
		exec("UPDATE folders SET visibility='public' WHERE id=$1", shared)
		// Both invited roles can write shared canvases using the workspace owner's entitlement.
		exec("UPDATE users SET subscription_tier='Free' WHERE id=$1", memberID)
		memberCanvas := uuid.NewString()
		memberBody := strings.Replace(strings.Replace(privateBody, newID, memberCanvas, 1), private, shared, 1)
		created := teamRequest("POST", teamPath, memberToken, memberBody, 201, "")
		teamRequest("POST", teamPath, memberToken, memberBody, 201, "")
		if created.Data.Canvas.UserID != owner || created.Data.Canvas.CreatedBy != memberID || created.Data.Canvas.FolderID != shared {
			t.Fatalf("incorrect workspace ownership or creator attribution: %+v", created.Data.Canvas)
		}
		var teamImage bytes.Buffer
		if err := png.Encode(&teamImage, image.NewRGBA(image.Rect(0, 0, 4, 6))); err != nil {
			t.Fatal(err)
		}
		teamDigest := sha256.Sum256(teamImage.Bytes())
		teamFile := hex.EncodeToString(teamDigest[:])
		teamAssetPath := teamPath + "/" + publicID + "/assets/" + teamFile
		decode(do(router, "PUT", teamAssetPath, memberToken, "image/png", teamImage.String()), 200, "")
		if got := do(router, "GET", teamAssetPath, adminToken, "", ""); got.Code != 200 || !bytes.Equal(got.Body.Bytes(), teamImage.Bytes()) {
			t.Fatal("second workspace member could not load the shared image")
		}
		decode(do(router, "GET", teamAssetPath, outsider, "", ""), 404, "NOT_FOUND")
		exec("UPDATE folders SET visibility='private' WHERE id=$1", shared)
		decode(do(router, "GET", teamAssetPath, memberToken, "", ""), 404, "NOT_FOUND")
		exec("UPDATE folders SET visibility='public' WHERE id=$1", shared)
		exec("UPDATE users SET subscription_status='canceled' WHERE id=$1", owner)
		decode(do(router, "PUT", teamAssetPath, memberToken, "image/png", teamImage.String()), 402, "WORKSPACE_PLUS_REQUIRED")
		exec("UPDATE users SET subscription_status='trialing' WHERE id=$1", owner)
		t.Run("explicit private viewers", func(t *testing.T) {
			id := uuid.NewString()
			body := strings.Replace(strings.Replace(privateBody, newID, id, 1), "Team cloud fixture", "Explicit viewer fixture", 1)
			teamRequest("POST", teamPath, staleFree, body, 201, "")
			path := teamPath + "/" + id
			viewers := path + "/viewers"
			memberGrant := viewers + "/" + memberID
			asset := path + "/assets/" + teamFile
			decode(do(router, "PUT", asset, staleFree, "image/png", teamImage.String()), 200, "")
			var unreferenced bytes.Buffer
			if err := png.Encode(&unreferenced, image.NewRGBA(image.Rect(0, 0, 5, 6))); err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(unreferenced.Bytes())
			unreferencedAsset := path + "/assets/" + hex.EncodeToString(digest[:])
			decode(do(router, "PUT", unreferencedAsset, staleFree, "image/png", unreferenced.String()), 200, "")
			currentScene := fmt.Sprintf(`{"version":1,"elements":[{"id":"current","type":"image","fileId":%q}],"notes":[]}`, teamFile)
			teamRequest("PUT", path, staleFree, save(1, uuid.NewString(), currentScene), 200, "")

			grant := func(method string) {
				t.Helper()
				if result := do(teamRouter, method, memberGrant, staleFree, "", ""); result.Code != 204 {
					t.Fatalf("%s private grant: %d %s", method, result.Code, result.Body.String())
				}
			}
			teamRequest("PUT", memberGrant, adminToken, "", 404, "NOT_FOUND")
			teamRequest("PUT", viewers+"/"+uuid.NewString(), staleFree, "", 404, "NOT_FOUND")
			teamRequest("PUT", otherPath+"/"+id+"/viewers/"+memberID, staleFree, "", 404, "NOT_FOUND")
			teamRequest("GET", path, memberToken, "", 404, "NOT_FOUND")
			grant("PUT")
			grant("PUT")
			roster := do(teamRouter, "GET", viewers, staleFree, "", "")
			if roster.Code != 200 || !strings.Contains(roster.Body.String(), memberID) {
				t.Fatalf("owner could not list the grant: %d %s", roster.Code, roster.Body.String())
			}
			teamRequest("GET", viewers, memberToken, "", 404, "NOT_FOUND")
			teamRequest("GET", path, memberToken, "", 200, "")
			teamRequest("GET", path, adminToken, "", 404, "NOT_FOUND")
			teamRequest("GET", path, outsider, "", 404, "NOT_FOUND")
			teamRequest("GET", teamPath+"?folder="+private, memberToken, "", 404, "NOT_FOUND")
			list := teamRequest("GET", teamPath+"?q=Explicit+viewer+fixture", memberToken, "", 200, "")
			if len(list.Data.Items) != 1 || list.Data.Items[0].ID != id {
				t.Fatalf("workspace list did not include only the granted private canvas: %+v", list.Data.Items)
			}
			teamRequest("PUT", path, memberToken, save(2, uuid.NewString(), scene), 404, "NOT_FOUND")
			teamRequest("POST", path+"/versions", memberToken, nameBody, 404, "NOT_FOUND")
			if result := do(router, "GET", asset, memberToken, "", ""); result.Code != 200 || !bytes.Equal(result.Body.Bytes(), teamImage.Bytes()) {
				t.Fatalf("viewer could not read the current image: %d", result.Code)
			}
			decode(do(router, "GET", unreferencedAsset, memberToken, "", ""), 404, "NOT_FOUND")
			decode(do(router, "PUT", asset, memberToken, "image/png", teamImage.String()), 404, "NOT_FOUND")
			grant("DELETE")
			grant("DELETE")
			teamRequest("GET", path, memberToken, "", 404, "NOT_FOUND")
			decode(do(router, "GET", asset, memberToken, "", ""), 404, "NOT_FOUND")

			grant("PUT")
			exec("UPDATE workspace_members SET status='suspended' WHERE workspace_id=$1 AND user_id=$2", team, memberID)
			teamRequest("GET", path, memberToken, "", 404, "NOT_FOUND")
			exec("UPDATE workspace_members SET status='active' WHERE workspace_id=$1 AND user_id=$2", team, memberID)
			teamRequest("GET", path, memberToken, "", 404, "NOT_FOUND")
			grant("PUT")
			exec("DELETE FROM workspace_members WHERE workspace_id=$1 AND user_id=$2", team, memberID)
			exec("INSERT INTO workspace_members (workspace_id,user_id,role) VALUES ($1,$2,'member')", team, memberID)
			teamRequest("GET", path, memberToken, "", 404, "NOT_FOUND")
			grant("PUT")
			exec("UPDATE drawings SET folder_id=$2 WHERE id=$1", id, shared)
			exec("UPDATE drawings SET folder_id=$2 WHERE id=$1", id, private)
			teamRequest("GET", path, memberToken, "", 404, "NOT_FOUND")
		})
		memberWrite := save(1, uuid.NewString(), richScene)
		teamRequest("PUT", teamPath+"/"+publicID, memberToken, memberWrite, 200, "")
		teamRequest("PUT", teamPath+"/"+publicID, memberToken, memberWrite, 200, "")
		teamRequest("PUT", teamPath+"/"+publicID, adminToken, save(1, uuid.NewString(), scene2), 409, "CANVAS_REVISION_CONFLICT")
		teamRequest("PUT", teamPath+"/"+publicID, adminToken, save(2, uuid.NewString(), scene2), 200, "")
		teamRequest("PUT", otherPath+"/"+publicID, memberToken, save(3, uuid.NewString(), richScene), 404, "NOT_FOUND")
		teamRequest("PUT", teamPath+"/"+publicID, outsider, save(3, uuid.NewString(), richScene), 404, "NOT_FOUND")
		teamRequest("PUT", teamPath+"/"+privateID, memberToken, save(1, uuid.NewString(), richScene), 404, "NOT_FOUND")
		teamRequest("PUT", teamPath+"/"+legacyPrivateID, adminToken, save(1, uuid.NewString(), richScene), 404, "NOT_FOUND")
		teamRequest("PUT", teamPath+"/"+memberCanvas, staleFree, save(1, uuid.NewString(), richScene), 200, "")
		if got := teamRequest("GET", teamPath+"/"+memberCanvas, memberToken, "", 200, ""); !bytes.Equal(got.Data.Payload, marshalScene(richScene)) {
			t.Fatal("member could not reopen the shared canvas with the owner's saved notes")
		}
		teamRequest("DELETE", teamPath+"/"+memberCanvas+"?expectedRevision=2&mutationId="+uuid.NewString(), memberToken, "", 404, "NOT_FOUND")
		var retainedEditor string
		if err := pool.QueryRow(ctx, "SELECT updated_by FROM drawings WHERE id=$1", publicID).Scan(&retainedEditor); err != nil || retainedEditor != adminID {
			t.Fatalf("shared save did not record the actual editor: %q (%v)", retainedEditor, err)
		}
		var sawMemberCreate bool
		for _, event := range feed(memberToken) {
			if event.TargetID == memberCanvas && event.Type == "canvas_created" && event.ActorID == memberID {
				sawMemberCreate = true
			}
		}
		if !sawMemberCreate {
			t.Fatal("workspace activity did not identify the member who created the canvas")
		}
		exec("UPDATE folders SET visibility='private' WHERE id=$1", shared)
		teamRequest("PUT", teamPath+"/"+publicID, memberToken, save(3, uuid.NewString(), richScene), 404, "NOT_FOUND")
		exec("UPDATE folders SET visibility='public' WHERE id=$1", shared)
		exec("UPDATE users SET subscription_status='canceled' WHERE id=$1", owner)
		teamRequest("PUT", teamPath+"/"+publicID, memberToken, save(3, uuid.NewString(), richScene), 402, "WORKSPACE_PLUS_REQUIRED")
		teamRequest("GET", teamPath+"/"+publicID, memberToken, "", 200, "")
		exec("UPDATE users SET subscription_status='trialing' WHERE id=$1", owner)
		rename := func(revision int64, mutation, title string) string {
			return fmt.Sprintf(`{"title":%q,"expectedRevision":%d,"mutationId":%q}`, title, revision, mutation)
		}
		renamePath := teamPath + "/" + memberCanvas + "/rename"
		mutation := uuid.NewString()
		body := rename(2, mutation, "  Renamed by workspace owner  ")
		teamRequest("PATCH", renamePath, memberToken, body, 404, "NOT_FOUND")
		teamRequest("PATCH", renamePath, adminToken, body, 404, "NOT_FOUND")
		teamRequest("PATCH", renamePath, outsider, body, 404, "NOT_FOUND")
		teamRequest("PATCH", strings.Replace(renamePath, team, otherTeam, 1), staleFree, body, 404, "NOT_FOUND")
		teamRequest("PATCH", "/"+memberCanvas+"/rename", staleFree, body, 404, "NOT_FOUND")
		teamRequest("PATCH", renamePath, staleFree, rename(2, uuid.NewString(), strings.Repeat("a", 101)), 422, "CANVAS_VALIDATION")
		teamRequest("PATCH", renamePath, staleFree, rename(1, uuid.NewString(), "Stale"), 409, "CANVAS_REVISION_CONFLICT")
		renamed := teamRequest("PATCH", renamePath, staleFree, body, 200, "").Data.Canvas
		if renamed.Title != "Renamed by workspace owner" || renamed.Revision != 3 || renamed.FolderID != shared ||
			renamed.UserID != owner || renamed.CreatedBy != memberID || renamed.ID != memberCanvas {
			t.Fatalf("unexpected rename acknowledgment: %+v", renamed)
		}
		if result := teamRequest("PATCH", renamePath, staleFree, body, 200, "").Data.Canvas; result != renamed {
			t.Fatal("rename retry changed the result")
		}
		teamRequest("PATCH", renamePath, staleFree, rename(2, mutation, "Different title"), 409, "CANVAS_MUTATION_CONFLICT")
		memberVersionPath := teamPath + "/" + memberCanvas + "/versions"
		historyAfterRename := teamRequest("GET", memberVersionPath, staleFree, "", 200, "")
		if len(historyAfterRename.Data.Items) != 2 {
			t.Fatal("expected a single new rename checkpoint")
		}
		gotVersion := teamRequest("GET", memberVersionPath+"/"+historyAfterRename.Data.Items[0].ID, staleFree, "", 200, "")
		if gotVersion.Data.Version.Label != "Renamed" || !bytes.Equal(gotVersion.Data.Payload, marshalScene(richScene)) {
			t.Fatal("rename checkpoint did not retain the drawing and notes")
		}
		if opened := teamRequest("GET", teamPath+"/"+memberCanvas, memberToken, "", 200, ""); opened.Data.Canvas.Title != renamed.Title ||
			!bytes.Equal(opened.Data.Payload, marshalScene(richScene)) {
			t.Fatal("member did not see the new title and unchanged notes")
		}
		teamRequest("PATCH", teamPath+"/"+newID+"/rename", staleFree, rename(7, uuid.NewString(), "Private renamed"), 200, "")
		renameCount := 0
		for _, event := range feed(memberToken) {
			if event.Type == "canvas_renamed" {
				if event.TargetID != memberCanvas || event.TargetName != renamed.Title || event.ActorID != owner {
					t.Fatalf("unexpected rename activity visible to member: %+v", event)
				}
				renameCount++
			}
		}
		if renameCount != 1 {
			t.Fatalf("expected one visible rename event, got %d", renameCount)
		}
		teamRequest("DELETE", teamPath+"/"+memberCanvas+"?expectedRevision=3&mutationId="+uuid.NewString(), staleFree, "", 200, "")
		teamRequest("PATCH", renamePath, staleFree, rename(4, uuid.NewString(), "Deleted"), 404, "NOT_FOUND")
		deletedHistory := teamRequest("GET", memberVersionPath, staleFree, "", 200, "")
		if len(deletedHistory.Data.Items) != 3 || deletedHistory.Data.Items[0].ID == "retained" {
			t.Fatal("deleting a renamed canvas should offer one deletion checkpoint")
		}
		moveRouter := NewRouter(deps)
		moveRequest := func(method, path, token, body string, status int, code string) canvasTestResponse {
			t.Helper()
			return decode(do(moveRouter, method, path, token, "application/json", body), status, code)
		}
		moveID := uuid.NewString()
		moveRequest("POST", teamPath, staleFree, strings.Replace(privateBody, newID, moveID, 1), 201, "")
		movePath := teamPath + "/" + moveID
		versionsPath := movePath + "/versions"
		oldVersion := moveRequest("GET", versionsPath, staleFree, "", 200, "").Data.Items[0].ID
		moveRequest("PUT", movePath, staleFree, save(1, uuid.NewString(), richScene), 200, "")
		moveBody := func(revision int, mutation, folder, visibility string) string {
			return fmt.Sprintf(`{"expectedRevision":%d,"mutationId":%q,"folderId":%q,"expectedVisibility":%q}`,
				revision, mutation, folder, visibility)
		}
		publish := moveBody(2, uuid.NewString(), shared, "public")
		moveRequest("PATCH", movePath+"/access", memberToken, publish, 404, "NOT_FOUND")
		moveRequest("PATCH", movePath+"/access", adminToken, publish, 404, "NOT_FOUND")
		moveRequest("PATCH", movePath+"/access", outsider, publish, 404, "NOT_FOUND")
		moveRequest("PATCH", movePath+"/access", staleFree, moveBody(2, uuid.NewString(), otherFolder, "public"), 404, "NOT_FOUND")
		moveRequest("PATCH", movePath+"/access", staleFree, moveBody(2, uuid.NewString(), shared, "private"), 409, "CANVAS_FOLDER_VISIBILITY_CONFLICT")
		moveRequest("PATCH", movePath+"/access", staleFree, moveBody(1, uuid.NewString(), shared, "public"), 409, "CANVAS_REVISION_CONFLICT")
		moveRequest("GET", movePath, memberToken, "", 404, "NOT_FOUND")
		moved := moveRequest("PATCH", movePath+"/access", staleFree, publish, 200, "").Data.Canvas
		if moved.ID != moveID || moved.FolderID != shared || moved.Revision != 3 ||
			moveRequest("PATCH", movePath+"/access", staleFree, publish, 200, "").Data.Canvas != moved {
			t.Fatal("move did not preserve identity or replay safely")
		}
		if got := moveRequest("GET", movePath, memberToken, "", 200, ""); !bytes.Equal(got.Data.Payload, marshalScene(richScene)) {
			t.Fatal("move did not share the current payload")
		}
		moveRequest("GET", versionsPath, memberToken, "", 402, "PLUS_REQUIRED")
		publishedHistory := moveRequest("GET", versionsPath, staleFree, "", 200, "")
		if len(publishedHistory.Data.Items) != 2 {
			t.Fatal("expected only one move checkpoint")
		}
		publicVersion := publishedHistory.Data.Items[0].ID
		if got := moveRequest("GET", versionsPath+"/"+publicVersion, staleFree, "", 200, ""); got.Data.Version.Label != "Moved" {
			t.Fatal("missing move checkpoint")
		}
		moveRequest("POST", versionsPath+"/"+oldVersion+"/restore", staleFree, restoreBody(3, uuid.NewString()), 409, "CANVAS_RESTORE_PRIVATE_VERSION")
		moveRequest("POST", versionsPath+"/"+publicVersion+"/restore", staleFree, restoreBody(3, uuid.NewString()), 200, "")
		moveEvents := 0
		for _, event := range feed(memberToken) {
			if event.TargetID == moveID {
				if event.Type == "canvas_created" {
					t.Fatal("pre-publication activity was exposed")
				}
				if event.Type == "canvas_moved" {
					moveEvents++
				}
			}
		}
		if moveEvents != 1 {
			t.Fatalf("expected one visible move event, got %d", moveEvents)
		}
		moveRequest("PATCH", movePath+"/access", staleFree, moveBody(4, uuid.NewString(), private, "private"), 200, "")
		moveRequest("GET", movePath, memberToken, "", 404, "NOT_FOUND")
		moveRequest("PUT", movePath, memberToken, save(4, uuid.NewString(), scene), 404, "NOT_FOUND")
		for _, event := range feed(memberToken) {
			if event.TargetID == moveID {
				t.Fatal("activity for the now-private canvas remained visible")
			}
		}
		if got := moveRequest("POST", versionsPath+"/"+oldVersion+"/restore", staleFree, restoreBody(5, uuid.NewString()), 200, ""); string(got.Data.Payload) != markdownScene {
			t.Fatal("original private checkpoint was not available for private restore")
		}
		moveRequest("PATCH", movePath+"/access", staleFree, moveBody(6, uuid.NewString(), shared, "public"), 200, "")
		moveRequest("POST", versionsPath+"/"+publicVersion+"/restore", staleFree, restoreBody(7, uuid.NewString()), 409, "CANVAS_RESTORE_PRIVATE_VERSION")
		bulkFolder := uuid.NewString()
		exec("INSERT INTO folders (id,workspace_id,name,visibility,created_by) VALUES ($1,$2,'Drafts','private',$3)", bulkFolder, team, owner)
		folderPath := teamPath + "/folders/" + bulkFolder
		folderRequest := func(method, path, token, body string, status int, code string) json.RawMessage {
			t.Helper()
			req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
			req.RemoteAddr = "[2001:db8::1]:12345"
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			moveRouter.ServeHTTP(rec, req)
			var out struct {
				Data  json.RawMessage
				Error struct{ Code string }
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != status || out.Error.Code != code {
				t.Fatalf("folder %s %s expected %d %s, got %d: %s", method, path, status, code, rec.Code, rec.Body)
			}
			return out.Data
		}
		liveID, trashID := uuid.NewString(), uuid.NewString()
		for _, id := range []string{liveID, trashID} {
			moveRequest("POST", teamPath, staleFree, strings.Replace(strings.Replace(privateBody, newID, id, 1), private, bulkFolder, 1), 201, "")
		}
		livePath, trashPath := teamPath+"/"+liveID, teamPath+"/"+trashID
		liveOld := moveRequest("GET", livePath+"/versions", staleFree, "", 200, "").Data.Items[0].ID
		moveRequest("DELETE", trashPath+"?expectedRevision=1&mutationId="+uuid.NewString(), staleFree, "", 200, "")
		folderRequest("GET", folderPath+"/impact", memberToken, "", 403, "FORBIDDEN")
		preview := func() workspaceDomain.FolderImpact {
			t.Helper()
			var impact workspaceDomain.FolderImpact
			if err := json.Unmarshal(folderRequest("GET", folderPath+"/impact", staleFree, "", 200, ""), &impact); err != nil ||
				impact.CanvasCount != 1 || impact.TrashCount != 1 || impact.BlockedCount != 0 || len(impact.Review) != 64 {
				t.Fatalf("unexpected folder preview: %+v (%v)", impact, err)
			}
			return impact
		}
		changeVisibility := func(visibility, review string) string {
			return fmt.Sprintf(`{"visibility":%q,"review":%q}`, visibility, review)
		}
		staleImpact := preview()
		moveRequest("PUT", livePath, staleFree, save(1, uuid.NewString(), richScene), 200, "")
		folderRequest("PATCH", folderPath, staleFree, changeVisibility("public", staleImpact.Review), 409, "FOLDER_IMPACT_CHANGED")
		folderRequest("PATCH", folderPath, staleFree, changeVisibility("public", preview().Review), 200, "")
		if got := moveRequest("GET", livePath, memberToken, "", 200, ""); got.Data.Canvas.Revision != 3 ||
			!bytes.Equal(got.Data.Payload, marshalScene(richScene)) {
			t.Fatal("publishing did not preserve the current drawing and notes")
		}
		moveRequest("POST", livePath+"/versions/"+liveOld+"/restore", staleFree, restoreBody(3, uuid.NewString()), 409, "CANVAS_RESTORE_PRIVATE_VERSION")
		folderRequest("PATCH", folderPath, staleFree, changeVisibility("private", preview().Review), 200, "")
		moveRequest("GET", livePath, memberToken, "", 404, "NOT_FOUND")
		relocate := func(folder, visibility string) string {
			return fmt.Sprintf(`{"destinationFolderId":%q,"expectedVisibility":%q,"review":%q}`, folder, visibility, preview().Review)
		}
		folderRequest("DELETE", folderPath, staleFree, relocate(otherFolder, "public"), 404, "NOT_FOUND")
		folderRequest("DELETE", folderPath, staleFree, relocate(shared, "private"), 409, "FOLDER_IMPACT_CHANGED")
		folderRequest("DELETE", folderPath, staleFree, relocate(shared, "public"), 200, "")
		folderRequest("GET", folderPath+"/impact", staleFree, "", 404, "NOT_FOUND")
		if got := moveRequest("GET", livePath, memberToken, "", 200, ""); got.Data.Canvas.FolderID != shared || got.Data.Canvas.Revision != 5 ||
			!bytes.Equal(got.Data.Payload, marshalScene(richScene)) {
			t.Fatal("deleting a folder failed to move its canvas into the reviewed destination")
		}
		trashHistory := moveRequest("GET", trashPath+"/versions", staleFree, "", 200, "")
		if len(trashHistory.Data.Items) != 2 || trashHistory.Data.Items[0].ID == "retained" {
			t.Fatal("relocation duplicated the deletion checkpoint")
		}
		recovered := moveRequest("POST", trashPath+"/versions/"+trashHistory.Data.Items[0].ID+"/restore", staleFree, restoreBody(5, uuid.NewString()), 200, "")
		if recovered.Data.Canvas.FolderID != shared || string(recovered.Data.Payload) != markdownScene {
			t.Fatal("recovery did not preserve the destination and notes")
		}
		moveRequest("GET", trashPath, memberToken, "", 404, "NOT_FOUND")
		exec("UPDATE workspace_members SET status='suspended' WHERE workspace_id=$1 AND user_id=$2", team, adminID)
		teamRequest("GET", teamPath+"/"+publicID, adminToken, "", 404, "NOT_FOUND")
		teamRequest("PUT", teamPath+"/"+publicID, adminToken, save(3, uuid.NewString(), richScene), 404, "NOT_FOUND")
		exec("DELETE FROM workspace_members WHERE workspace_id=$1 AND user_id=$2", team, memberID)
		teamRequest("GET", teamPath, memberToken, "", 404, "NOT_FOUND")
		teamRequest("GET", teamPath+"/"+publicID, memberToken, "", 404, "NOT_FOUND")
		teamRequest("PUT", teamPath+"/"+publicID, memberToken, save(3, uuid.NewString(), richScene), 404, "NOT_FOUND")
	}
	verifyTeamCanvas()

	stalePlus, _, err := authModule.TokenService.GenerateAccessToken(&authDomain.User{
		ID: owner, SubscriptionTier: authDomain.TierPlus, SubscriptionStatus: authDomain.StatusActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	exec("UPDATE users SET subscription_status='canceled' WHERE id=$1", owner)
	request("GET", "", stalePlus, "", 402, "PLUS_REQUIRED")
	request("DELETE", deletePath, stalePlus, "", 402, "PLUS_REQUIRED")
	request("PUT", path, stalePlus, save(3, uuid.NewString(), scene), 402, "PLUS_REQUIRED")
}
