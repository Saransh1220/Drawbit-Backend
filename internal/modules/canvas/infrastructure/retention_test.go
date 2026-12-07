package infrastructure

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/shared/crypto"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRetentionPreviewLimitAndIdentity(t *testing.T) {
	items := make([]retentionCandidate, retentionBatchSize+1)
	items[0] = retentionCandidate{ID: "version", CanvasID: "canvas", Revision: 1, AgeFrom: time.Now()}
	report, batch := previewRetention(RetainHistory, "database-a", items)
	if !report.More || report.Candidates != retentionBatchSize || len(batch) != retentionBatchSize || len(report.Confirmation) != 64 {
		t.Fatalf("unexpected preview: %+v", report)
	}
	same, _ := previewRetention(RetainHistory, "database-a", batch)
	if same.More || same.Confirmation != report.Confirmation {
		t.Fatal("the same batch should have the same confirmation")
	}
	otherScope, _ := previewRetention(RetainTrash, "database-a", batch)
	otherTarget, _ := previewRetention(RetainHistory, "database-b", batch)
	items[0].Revision++
	changed, _ := previewRetention(RetainHistory, "database-a", batch)
	empty, _ := previewRetention(RetainHistory, "database-a", nil)
	if otherScope.Confirmation == report.Confirmation || otherTarget.Confirmation == report.Confirmation ||
		changed.Confirmation == report.Confirmation || empty.Confirmation != "" {
		t.Fatal("confirmation must bind the reviewed scope, target and revisions")
	}
	if _, err := (&Repository{}).RunRetention(t.Context(), "bad", ""); err == nil {
		t.Fatal("accepted invalid scope")
	}
}

func TestCanvasRetentionWithPostgres(t *testing.T) {
	pool := retentionTestPool(t)
	ctx := t.Context()
	repo := NewRepository(pool)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	retain := func(scope RetentionScope, confirmation string) RetentionReport {
		t.Helper()
		report, err := repo.RunRetention(ctx, scope, confirmation)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	assertCount := func(want int, sql string, args ...any) {
		t.Helper()
		var got int
		if err := pool.QueryRow(ctx, sql, args...).Scan(&got); err != nil || got != want {
			t.Fatalf("count = %d, want %d, err = %v", got, want, err)
		}
	}
	exec("INSERT INTO users (id) VALUES ('owner')")
	exec(`INSERT INTO workspaces (id,owner_id,name) VALUES ('team','owner','Team')`)
	exec(`INSERT INTO folders (id,workspace_id,name,created_by) VALUES ('general','team','General','owner')`)
	exec(`INSERT INTO drawings (id,user_id,created_by,updated_by,workspace_id,folder_id,
		elements_encrypted,rest_key_id,rest_cipher_format,deleted_at,deleted_by)
		SELECT id,'owner','owner','owner',workspace,folder,'cipher',CASE WHEN id <> 'legacy-trash' THEN 'test' END,
			CASE WHEN id <> 'legacy-trash' THEN $1 END,
			CASE WHEN days IS NOT NULL THEN now()-make_interval(days=>days) END,
			CASE WHEN days IS NOT NULL THEN 'owner' END
		FROM (VALUES ('busy',NULL,NULL,NULL::int), ('aged','team','general',NULL),
			('old-trash','team','general',40), ('recent-trash',NULL,NULL,29),
			('named-trash',NULL,NULL,40), ('legacy-trash',NULL,NULL,40),
			('legacy-notes',NULL,NULL,40), ('legacy-version',NULL,NULL,40),
			('recovered-trash',NULL,NULL,40), ('busy-trash',NULL,NULL,40))
		AS f(id,workspace,folder,days)`, crypto.Format)
	exec(`INSERT INTO drawing_versions (id,drawing_id,title,actor_id,actor_name,reason,label,
		elements_encrypted,rest_key_id,rest_cipher_format,source_revision,created_at)
		SELECT 'busy-'||n,'busy','Fixture','owner','Owner','autosave','Autosaved',
			'cipher','test',$1,n,now() - make_interval(hours=>n)
		FROM generate_series(1, 205) n`, crypto.Format)
	exec(`INSERT INTO drawing_versions (id,drawing_id,workspace_id,title,actor_id,actor_name,reason,label,
		elements_encrypted,rest_key_id,rest_cipher_format,source_revision,created_at)
		SELECT id,canvas,workspace,'Fixture','owner','Owner',reason,reason,'cipher','test',$1,
			revision,now()-make_interval(days=>days)
		FROM (VALUES ('keep-newest','aged','team','autosave',2,90),
			('expire','aged','team','autosave',1,91), ('create','aged','team','create',1,92),
			('before-restore','aged','team','before_restore',1,92),
			('named','aged','team','named',1,140), ('trash-recovery','old-trash','team','delete',1,40),
			('trash-named','named-trash',NULL,'named',1,41)) f(id,canvas,workspace,reason,revision,days)`, crypto.Format)
	exec(`INSERT INTO drawing_versions (id,drawing_id,title,actor_id,actor_name,payload_mode)
		VALUES ('unmanaged','legacy-version','Fixture','owner','Owner','share'),
		       ('unmanaged-live','busy','Fixture','owner','Owner','share')`)
	exec(`INSERT INTO drawing_notes (id,drawing_id,created_by) VALUES ('old-notes','legacy-notes','owner')`)

	history := retain(RetainHistory, "")
	if history.Candidates != 100 || !history.More || history.Deleted != 0 {
		t.Fatalf("history preview = %+v", history)
	}
	assertCount(206, "SELECT count(*) FROM drawing_versions WHERE drawing_id='busy'")
	if _, err := repo.RunRetention(ctx, RetainTrash, history.Confirmation); !errors.Is(err, ErrRetentionPreviewChanged) {
		t.Fatalf("cross-scope confirmation = %v", err)
	}
	if applied := retain(RetainHistory, history.Confirmation); applied.Deleted != 100 || applied.Confirmation != "" {
		t.Fatalf("history apply = %+v", applied)
	}
	if _, err := repo.RunRetention(ctx, RetainHistory, history.Confirmation); !errors.Is(err, ErrRetentionPreviewChanged) {
		t.Fatalf("replayed confirmation = %v", err)
	}
	history = retain(RetainHistory, "")
	if history.Candidates != 6 || history.More {
		t.Fatalf("remaining history = %+v", history)
	}
	retain(RetainHistory, history.Confirmation)
	assertCount(100, "SELECT count(*) FROM drawing_versions WHERE drawing_id='busy' AND rest_cipher_format IS NOT NULL")
	assertCount(6, `SELECT count(*) FROM drawing_versions
		WHERE id IN ('keep-newest','create','before-restore','named','trash-recovery','unmanaged-live')`)
	assertCount(0, "SELECT count(*) FROM drawing_versions WHERE id='expire'")

	trash := retain(RetainTrash, "")
	if trash.Candidates != 3 || trash.Deleted != 0 {
		t.Fatalf("trash preview = %+v", trash)
	}
	exec("UPDATE drawings SET deleted_at=NULL,deleted_by=NULL,revision=2 WHERE id='recovered-trash'")
	if _, err := repo.RunRetention(ctx, RetainTrash, trash.Confirmation); !errors.Is(err, ErrRetentionPreviewChanged) {
		t.Fatalf("stale trash preview = %v", err)
	}
	trash = retain(RetainTrash, "")
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT id FROM drawings WHERE id='busy-trash' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	var dbErr *pgconn.PgError
	if _, err = repo.RunRetention(ctx, RetainTrash, trash.Confirmation); !errors.As(err, &dbErr) || dbErr.Code != "55P03" {
		t.Fatalf("locked canvas should abort the whole batch, got %v", err)
	}
	assertCount(2, "SELECT count(*) FROM drawings WHERE id IN ('busy-trash','old-trash')")
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if applied := retain(RetainTrash, trash.Confirmation); applied.Deleted != 2 {
		t.Fatalf("trash apply = %+v", applied)
	}
	assertCount(8, "SELECT count(*) FROM drawings")
	assertCount(0, "SELECT count(*) FROM drawing_versions WHERE id='trash-recovery'")
	assertCount(1, "SELECT count(*) FROM drawing_notes WHERE id='old-notes'")
}

func retentionTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DRAWBIT_TEST_DATABASE_URL")
	if testing.Short() || dsn == "" {
		t.Skip("requires a disposable PostgreSQL test database")
	}
	ctx := t.Context()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	schema := "retention_" + uuid.NewString()[:8]
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	migrations, err := filepath.Glob("../../../../db/migrations/*.up.sql")
	if err != nil || len(migrations) == 0 {
		t.Fatalf("find migrations: %v", err)
	}
	for _, migration := range migrations {
		sql, err := os.ReadFile(migration)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("%s: %v", migration, err)
		}
	}
	return pool
}
