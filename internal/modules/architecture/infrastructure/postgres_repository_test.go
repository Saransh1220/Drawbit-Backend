package infrastructure

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/drawbit/backend/internal/modules/architecture/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresRepositoryPersistenceConcurrencyAndSync(t *testing.T) {
	url := os.Getenv("DRAWBIT_TEST_DATABASE_URL")
	if url == "" || testing.Short() {
		t.Skip("requires migrated test database")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	adminID, memberID, anonID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	_, err = pool.Exec(ctx, `
		INSERT INTO users (id, is_admin, is_anonymous) VALUES
			($1, true, false),
			($2, false, false),
			($3, true, true)
	`, adminID, memberID, anonID)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DELETE FROM users WHERE id IN ($1,$2,$3)", adminID, memberID, anonID)

	repo := NewPostgresRepository(pool)
	slug := "qa-pg-" + uuid.NewString()[:8]
	defer func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM architecture_component_revisions WHERE slug = $1", slug)
		_, _ = pool.Exec(context.Background(), "DELETE FROM architecture_components WHERE slug = $1", slug)
	}()

	// Verify seeded redis-cache rev 1 hash matches Go CanonicalSketchHash byte-for-byte
	redisRev1, err := repo.GetComponentRevision(ctx, "redis-cache", 1)
	if err != nil {
		t.Fatalf("expected seeded redis-cache@1: %v", err)
	}
	expectedHash, err := domain.CanonicalSketchHash(redisRev1.Strokes)
	if err != nil || redisRev1.ContentHash != expectedHash {
		t.Fatalf("redis-cache@1 SQL hash mismatch: db=%s go=%s err=%v", redisRev1.ContentHash, expectedHash, err)
	}

	// Non-admin and anonymous-admin rejected
	input, h1, err := domain.NormalizeAndValidateCreate(domain.CreateComponentInput{
		Slug: slug, Label: "QA Postgres", Description: "Test node",
		Category: "Storage", Provider: "database", Keywords: []string{"pg"},
		Strokes: domain.Sketch{{{10, 10}, {90, 60}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateComponent(ctx, memberID, input, h1); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected member forbidden, got %v", err)
	}
	if _, err := repo.CreateComponent(ctx, anonID, input, h1); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected anonymous admin forbidden, got %v", err)
	}

	// Create succeeds, duplicate slug returns conflict
	created, err := repo.CreateComponent(ctx, adminID, input, h1)
	if err != nil || created.Revision != 1 {
		t.Fatalf("create failed: %+v %v", created, err)
	}
	if _, err := repo.CreateComponent(ctx, adminID, input, h1); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected conflict on duplicate slug, got %v", err)
	}

	// Concurrent publish gets distinct sequential revisions 2 and 3
	s2 := domain.Sketch{{{5, 5}, {50, 50}}}
	h2, _ := domain.CanonicalSketchHash(s2)
	s3 := domain.Sketch{{{12, 12}, {80, 70}}}
	h3, _ := domain.CanonicalSketchHash(s3)
	var wg sync.WaitGroup
	revs := make([]int, 2)
	errs := make([]error, 2)
	for i, spec := range []struct {
		s domain.Sketch
		h string
	}{{s2, h2}, {s3, h3}} {
		wg.Add(1)
		go func(idx int, strokes domain.Sketch, hash string) {
			defer wg.Done()
			res, e := repo.PublishRevision(ctx, adminID, slug, strokes, hash)
			errs[idx] = e
			if res != nil {
				revs[idx] = res.Revision
			}
		}(i, spec.s, spec.h)
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || revs[0] == revs[1] || revs[0]+revs[1] != 5 {
		t.Fatalf("expected concurrent revisions {2,3}, got revs=%v errs=%v", revs, errs)
	}

	// Rev 1 remains immutable
	r1, err := repo.GetComponentRevision(ctx, slug, 1)
	if err != nil || r1.ContentHash != h1 {
		t.Fatalf("rev 1 mutated: %+v %v", r1, err)
	}

	// Batch resolves pinned, latest, and missing in one call
	resolved, missing, err := repo.GetComponentBatch(ctx, []domain.ComponentRef{
		{Slug: slug, Revision: 1},
		{Slug: slug, Revision: 0},
		{Slug: "no-such-comp", Revision: 2},
	})
	if err != nil || len(resolved) != 2 || len(missing) != 1 || missing[0] != "no-such-comp@2" {
		t.Fatalf("unexpected batch result: resolved=%d missing=%v err=%v", len(resolved), missing, err)
	}

	// Deprecate hides from default manifest but explicit reads still succeed
	dep := domain.StatusDeprecated
	if _, err := repo.UpdateComponent(ctx, adminID, slug, domain.UpdateComponentInput{Status: &dep}); err != nil {
		t.Fatalf("update failed: %v", err)
	}
	active, err := repo.ListComponents(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range active {
		if c.Slug == slug {
			t.Fatal("deprecated component should not appear in default active list")
		}
	}

	// ListComponentsWithStrokes & GetComponentLatest & ExportAll
	withStrokes, err := repo.ListComponentsWithStrokes(ctx, true)
	if err != nil || len(withStrokes) < 2 {
		t.Fatalf("expected components with strokes, got %d err=%v", len(withStrokes), err)
	}
	latest, err := repo.GetComponentLatest(ctx, slug)
	if err != nil || latest.LatestRevision != 3 {
		t.Fatalf("expected latest revision 3, got %+v err=%v", latest, err)
	}
	exported, err := repo.ExportAll(ctx)
	if err != nil || len(exported) < 2 {
		t.Fatalf("expected exported components, got %d err=%v", len(exported), err)
	}

	// Sync pack: strict mismatch fails; matching pack is idempotent; new revision inserts cleanly
	badPack := domain.PackComponent{
		Slug: slug, Label: "QA Postgres", Category: "Storage", Provider: "database", Kind: "node",
		Keywords: []string{"pg"}, Aliases: []string{}, DefaultWidth: 160, DefaultHeight: 124, Status: "active",
		Revisions: []domain.PackRevision{{Revision: 1, Strokes: s2, ContentHash: h2}},
	}
	if _, err := repo.SyncPackComponent(ctx, badPack, true); !errors.Is(err, domain.ErrRevisionHashMismatch) {
		t.Fatalf("expected hash mismatch in strict mode, got %v", err)
	}
	goodPack := badPack
	goodPack.Revisions = []domain.PackRevision{{Revision: 1, Strokes: input.Strokes, ContentHash: h1}}
	syncRes, err := repo.SyncPackComponent(ctx, goodPack, true)
	if err != nil || syncRes.RevisionsInserted != 0 || syncRes.RevisionsSkipped != 1 {
		t.Fatalf("expected idempotent skip, got %+v %v", syncRes, err)
	}

	// Insert brand-new component via SyncPackComponent
	syncSlug := "qa-sync-" + uuid.NewString()[:8]
	defer func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM architecture_component_revisions WHERE slug = $1", syncSlug)
		_, _ = pool.Exec(context.Background(), "DELETE FROM architecture_components WHERE slug = $1", syncSlug)
	}()
	newPack := domain.PackComponent{
		Slug: syncSlug, Label: "QA Sync", Category: "Cloud", Provider: "aws", Kind: "node",
		Keywords: []string{"sync"}, Aliases: []string{}, DefaultWidth: 160, DefaultHeight: 124, Status: "active",
		Revisions: []domain.PackRevision{{Revision: 1, Strokes: s2, ContentHash: h2}},
	}
	insRes, err := repo.SyncPackComponent(ctx, newPack, true)
	if err != nil || insRes.RevisionsInserted != 1 || insRes.RevisionsSkipped != 0 {
		t.Fatalf("expected new sync insert, got %+v %v", insRes, err)
	}
}
