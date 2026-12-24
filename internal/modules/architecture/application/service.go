package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/drawbit/backend/internal/modules/architecture/domain"
)

type Service struct {
	repo domain.Repository
}

func NewService(repo domain.Repository) *Service {
	return &Service{repo: repo}
}

type ManifestResult struct {
	Components []domain.Component
	ETag       string
}

type ManifestWithStrokesResult struct {
	Components []domain.ComponentWithStrokes
	ETag       string
}

type ComponentResult struct {
	Component *domain.ComponentWithStrokes
	ETag      string
}

type BundleResult struct {
	Components map[string]domain.ComponentWithStrokes
	Missing    []string
	AllPinned  bool
}

func (s *Service) ListManifest(ctx context.Context, includeDeprecated bool) (ManifestResult, error) {
	items, err := s.repo.ListComponents(ctx, includeDeprecated)
	if err != nil {
		return ManifestResult{}, err
	}
	return ManifestResult{
		Components: items,
		ETag:       ComputeETag(items),
	}, nil
}

func (s *Service) ListManifestWithStrokes(ctx context.Context, includeDeprecated bool) (ManifestWithStrokesResult, error) {
	items, err := s.repo.ListComponentsWithStrokes(ctx, includeDeprecated)
	if err != nil {
		return ManifestWithStrokesResult{}, err
	}
	return ManifestWithStrokesResult{
		Components: items,
		ETag:       ComputeETag(items),
	}, nil
}

func (s *Service) GetLatest(ctx context.Context, slug string) (ComponentResult, error) {
	slug = strings.TrimSpace(slug)
	if err := domain.ValidateSlug(slug); err != nil {
		return ComponentResult{}, err
	}
	item, err := s.repo.GetComponentLatest(ctx, slug)
	if err != nil {
		return ComponentResult{}, err
	}
	return ComponentResult{
		Component: item,
		ETag:      fmt.Sprintf(`"%s-%d-%s"`, item.Slug, item.Revision, item.ContentHash[:16]),
	}, nil
}

func (s *Service) GetRevision(ctx context.Context, slug string, revision int) (ComponentResult, error) {
	slug = strings.TrimSpace(slug)
	if err := domain.ValidateSlug(slug); err != nil {
		return ComponentResult{}, err
	}
	if revision < 1 || revision > domain.MaxRevisionNumber {
		return ComponentResult{}, domain.ValidationError("revision must be a positive 32-bit integer")
	}
	item, err := s.repo.GetComponentRevision(ctx, slug, revision)
	if err != nil {
		return ComponentResult{}, err
	}
	return ComponentResult{
		Component: item,
		ETag:      fmt.Sprintf(`"%s-%d-%s"`, item.Slug, item.Revision, item.ContentHash[:16]),
	}, nil
}

func (s *Service) GetBundle(ctx context.Context, rawRefs string) (BundleResult, error) {
	refs, err := domain.ParseBatchRefs(rawRefs)
	if err != nil {
		return BundleResult{}, err
	}
	resolved, missing, err := s.repo.GetComponentBatch(ctx, refs)
	if err != nil {
		return BundleResult{}, err
	}
	allPinned := len(missing) == 0
	for _, ref := range refs {
		if ref.Revision == 0 {
			allPinned = false
			break
		}
	}
	return BundleResult{
		Components: resolved,
		Missing:    missing,
		AllPinned:  allPinned,
	}, nil
}

func (s *Service) CreateComponent(ctx context.Context, actorID string, input domain.CreateComponentInput) (*domain.ComponentWithStrokes, error) {
	if strings.TrimSpace(actorID) == "" {
		return nil, domain.ErrForbidden
	}
	normalized, hash, err := domain.NormalizeAndValidateCreate(input)
	if err != nil {
		return nil, err
	}
	return s.repo.CreateComponent(ctx, actorID, normalized, hash)
}

func (s *Service) PublishRevision(ctx context.Context, actorID string, slug string, strokes domain.Sketch) (*domain.ComponentWithStrokes, error) {
	if strings.TrimSpace(actorID) == "" {
		return nil, domain.ErrForbidden
	}
	slug = strings.TrimSpace(slug)
	if err := domain.ValidateSlug(slug); err != nil {
		return nil, err
	}
	normalized, err := domain.NormalizeAndValidateSketch(strokes)
	if err != nil {
		return nil, err
	}
	hash, err := domain.CanonicalSketchHash(normalized)
	if err != nil {
		return nil, err
	}
	return s.repo.PublishRevision(ctx, actorID, slug, normalized, hash)
}

func (s *Service) UpdateComponent(ctx context.Context, actorID string, slug string, input domain.UpdateComponentInput) (*domain.Component, error) {
	if strings.TrimSpace(actorID) == "" {
		return nil, domain.ErrForbidden
	}
	slug = strings.TrimSpace(slug)
	if err := domain.ValidateSlug(slug); err != nil {
		return nil, err
	}
	normalized, err := domain.NormalizeAndValidateUpdate(input)
	if err != nil {
		return nil, err
	}
	return s.repo.UpdateComponent(ctx, actorID, slug, normalized)
}

func (s *Service) ExportPack(ctx context.Context, outDir string) (int, error) {
	packs, err := s.repo.ExportAll(ctx)
	if err != nil {
		return 0, err
	}
	if err := WritePackDir(outDir, packs); err != nil {
		return 0, err
	}
	return len(packs), nil
}

type SyncSummary struct {
	Components        int
	MetadataUpserted  int
	RevisionsInserted int
	RevisionsSkipped  int
	Results           []domain.SyncComponentResult
}

func (s *Service) SyncPack(ctx context.Context, packDir string, strict bool) (SyncSummary, error) {
	packs, err := ReadPackDir(packDir)
	if err != nil {
		return SyncSummary{}, err
	}
	summary := SyncSummary{
		Components: len(packs),
		Results:    make([]domain.SyncComponentResult, 0, len(packs)),
	}
	for _, pack := range packs {
		res, err := s.repo.SyncPackComponent(ctx, pack, strict)
		if err != nil {
			return summary, err
		}
		summary.Results = append(summary.Results, res)
		if res.MetadataUpserted {
			summary.MetadataUpserted++
		}
		summary.RevisionsInserted += res.RevisionsInserted
		summary.RevisionsSkipped += res.RevisionsSkipped
	}
	return summary, nil
}

func ComputeETag(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return `""`
	}
	sum := sha256.Sum256(raw)
	return `"` + hex.EncodeToString(sum[:12]) + `"`
}
