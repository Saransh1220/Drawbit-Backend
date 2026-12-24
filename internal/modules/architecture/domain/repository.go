package domain

import "context"

type Repository interface {
	ListComponents(ctx context.Context, includeDeprecated bool) ([]Component, error)
	ListComponentsWithStrokes(ctx context.Context, includeDeprecated bool) ([]ComponentWithStrokes, error)
	GetComponentLatest(ctx context.Context, slug string) (*ComponentWithStrokes, error)
	GetComponentRevision(ctx context.Context, slug string, revision int) (*ComponentWithStrokes, error)
	GetComponentBatch(ctx context.Context, refs []ComponentRef) (map[string]ComponentWithStrokes, []string, error)
	CreateComponent(ctx context.Context, actorID string, input CreateComponentInput, contentHash string) (*ComponentWithStrokes, error)
	PublishRevision(ctx context.Context, actorID string, slug string, strokes Sketch, contentHash string) (*ComponentWithStrokes, error)
	UpdateComponent(ctx context.Context, actorID string, slug string, input UpdateComponentInput) (*Component, error)
	ExportAll(ctx context.Context) ([]PackComponent, error)
	SyncPackComponent(ctx context.Context, pack PackComponent, strict bool) (SyncComponentResult, error)
}

type SyncComponentResult struct {
	Slug              string
	MetadataUpserted  bool
	RevisionsInserted int
	RevisionsSkipped  int
}
