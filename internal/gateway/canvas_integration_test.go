package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/auth"
	authDomain "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/billing"
	"github.com/drawbit/backend/internal/modules/canvas"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type canvasTestResponse struct {
	Error struct {
		Code    string
		Details map[string]int64
	}
	Data struct {
		Canvas struct {
			ID, UserID, CreatedBy, Title   string
			Revision, CreatedAt, UpdatedAt int64
		}
		Payload    json.RawMessage
		Items      []struct{ ID string }
		NextCursor *string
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
	deps := RouterDeps{Config: cfg, Logger: logger, DBPool: pool, AuthModule: authModule,
		BillingHandler: billing.NewModule(pool, cfg), CanvasModule: canvasModule}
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

	do := func(router http.Handler, method, path, token, media, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/canvases"+path, strings.NewReader(body))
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
	exec("UPDATE drawing_versions SET created_at = clock_timestamp() - interval '31 seconds' WHERE drawing_id=$1", id)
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
	exec("UPDATE drawings SET deleted_at=clock_timestamp(), deleted_by=user_id WHERE id=$1", second)
	request("GET", "/"+second, staleFree, "", 404, "NOT_FOUND")
	request("PUT", "/"+second, staleFree, save(1, uuid.NewString(), scene), 404, "NOT_FOUND")
	exec("UPDATE drawings SET elements_encrypted=$2 WHERE id=$1", id, versionCiphertext)
	request("GET", path, staleFree, "", 500, "INTERNAL_SERVER_ERROR")

	stalePlus, _, err := authModule.TokenService.GenerateAccessToken(&authDomain.User{
		ID: owner, SubscriptionTier: authDomain.TierPlus, SubscriptionStatus: authDomain.StatusActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	exec("UPDATE users SET subscription_status='canceled' WHERE id=$1", owner)
	request("GET", "", stalePlus, "", 402, "PLUS_REQUIRED")
	request("PUT", path, stalePlus, save(3, uuid.NewString(), scene), 402, "PLUS_REQUIRED")
}
