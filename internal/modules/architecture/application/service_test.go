package application

import (
	"context"
	"testing"

	"github.com/drawbit/backend/internal/modules/architecture/domain"
)

type fakePackRepo struct {
	exported []domain.PackComponent
	synced   []domain.PackComponent
}

func (f *fakePackRepo) ListComponents(_ context.Context, _ bool) ([]domain.Component, error) {
	return []domain.Component{{Slug: "redis-cache", Label: "Redis Cache"}}, nil
}
func (f *fakePackRepo) ListComponentsWithStrokes(_ context.Context, _ bool) ([]domain.ComponentWithStrokes, error) {
	return nil, nil
}
func (f *fakePackRepo) GetComponentLatest(_ context.Context, _ string) (*domain.ComponentWithStrokes, error) {
	return nil, domain.ErrNotFound
}
func (f *fakePackRepo) GetComponentRevision(_ context.Context, _ string, _ int) (*domain.ComponentWithStrokes, error) {
	return nil, domain.ErrRevisionNotFound
}
func (f *fakePackRepo) GetComponentBatch(_ context.Context, _ []domain.ComponentRef) (map[string]domain.ComponentWithStrokes, []string, error) {
	return nil, nil, nil
}
func (f *fakePackRepo) CreateComponent(_ context.Context, _ string, _ domain.CreateComponentInput, _ string) (*domain.ComponentWithStrokes, error) {
	return nil, nil
}
func (f *fakePackRepo) PublishRevision(_ context.Context, _ string, _ string, _ domain.Sketch, _ string) (*domain.ComponentWithStrokes, error) {
	return nil, nil
}
func (f *fakePackRepo) UpdateComponent(_ context.Context, _ string, _ string, _ domain.UpdateComponentInput) (*domain.Component, error) {
	return nil, nil
}
func (f *fakePackRepo) ExportAll(_ context.Context) ([]domain.PackComponent, error) {
	return f.exported, nil
}
func (f *fakePackRepo) SyncPackComponent(_ context.Context, p domain.PackComponent, _ bool) (domain.SyncComponentResult, error) {
	f.synced = append(f.synced, p)
	return domain.SyncComponentResult{Slug: p.Slug, MetadataUpserted: true, RevisionsInserted: len(p.Revisions)}, nil
}

func TestServiceManifestExportAndSync(t *testing.T) {
	hash, _ := domain.CanonicalSketchHash(domain.Sketch{{{10, 10}, {90, 60}}})
	repo := &fakePackRepo{
		exported: []domain.PackComponent{
			{
				Slug: "redis-cache", Label: "Redis Cache", Category: "Storage", Provider: "database",
				Kind: "node", Keywords: []string{"redis"}, Aliases: []string{}, DefaultWidth: 160, DefaultHeight: 124,
				Status: domain.StatusActive, Revisions: []domain.PackRevision{{Revision: 1, ContentHash: hash, Strokes: domain.Sketch{{{10, 10}, {90, 60}}}}},
			},
		},
	}
	svc := NewService(repo)
	ctx := context.Background()

	manifest, err := svc.ListManifest(ctx, false)
	if err != nil || len(manifest.Components) != 1 || manifest.ETag == "" {
		t.Fatalf("unexpected manifest: %+v %v", manifest, err)
	}
	dir := t.TempDir()
	n, err := svc.ExportPack(ctx, dir)
	if err != nil || n != 1 {
		t.Fatalf("export failed: %d %v", n, err)
	}
	summary, err := svc.SyncPack(ctx, dir, true)
	if err != nil || summary.Components != 1 || summary.RevisionsInserted != 1 || summary.MetadataUpserted != 1 {
		t.Fatalf("sync failed: %+v %v", summary, err)
	}
	if _, err := svc.CreateComponent(ctx, "", domain.CreateComponentInput{}); err != domain.ErrForbidden {
		t.Fatalf("expected forbidden for empty actor create, got %v", err)
	}
	if _, err := svc.PublishRevision(ctx, "", "redis-cache", nil); err != domain.ErrForbidden {
		t.Fatalf("expected forbidden for empty actor publish, got %v", err)
	}
	if _, err := svc.UpdateComponent(ctx, "", "redis-cache", domain.UpdateComponentInput{}); err != domain.ErrForbidden {
		t.Fatalf("expected forbidden for empty actor update, got %v", err)
	}
}
