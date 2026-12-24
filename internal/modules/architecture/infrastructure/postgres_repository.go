package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/drawbit/backend/internal/modules/architecture/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresRepository struct {
	pool *pgxpool.Pool
}

func NewPostgresRepository(pool *pgxpool.Pool) *PostgresRepository {
	return &PostgresRepository{pool: pool}
}

func ensureNonAnonymousAdmin(ctx context.Context, tx pgx.Tx, actorID string) error {
	var allowed bool
	err := tx.QueryRow(
		ctx,
		"SELECT is_admin AND NOT is_anonymous FROM users WHERE id = $1 FOR SHARE",
		actorID,
	).Scan(&allowed)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !allowed) {
		return domain.ErrForbidden
	}
	if err != nil {
		return fmt.Errorf("verify admin entitlement: %w", err)
	}
	return nil
}

func scanComponent(row pgx.Row) (domain.Component, error) {
	var c domain.Component
	err := row.Scan(
		&c.Slug, &c.Label, &c.Description, &c.Category, &c.Provider, &c.Kind,
		&c.Keywords, &c.Aliases, &c.DefaultWidth, &c.DefaultHeight,
		&c.Status, &c.Featured, &c.LatestRevision, &c.CreatedAt, &c.UpdatedAt,
	)
	if c.Keywords == nil {
		c.Keywords = []string{}
	}
	if c.Aliases == nil {
		c.Aliases = []string{}
	}
	return c, err
}

func scanComponentWithStrokes(row pgx.Row) (domain.ComponentWithStrokes, error) {
	var out domain.ComponentWithStrokes
	var rawStrokes []byte
	err := row.Scan(
		&out.Slug, &out.Label, &out.Description, &out.Category, &out.Provider, &out.Kind,
		&out.Keywords, &out.Aliases, &out.DefaultWidth, &out.DefaultHeight,
		&out.Status, &out.Featured, &out.LatestRevision, &out.CreatedAt, &out.UpdatedAt,
		&out.Revision, &rawStrokes, &out.ContentHash, &out.PublishedAt,
	)
	if err != nil {
		return out, err
	}
	if out.Keywords == nil {
		out.Keywords = []string{}
	}
	if out.Aliases == nil {
		out.Aliases = []string{}
	}
	if err := json.Unmarshal(rawStrokes, &out.Strokes); err != nil {
		return out, fmt.Errorf("decode strokes for %s@%d: %w", out.Slug, out.Revision, err)
	}
	return out, nil
}

const componentCols = `
	c.slug, c.label, c.description, c.category, c.provider, c.kind,
	c.keywords, c.aliases, c.default_width, c.default_height,
	c.status, c.featured, c.latest_revision, c.created_at, c.updated_at
`

func (r *PostgresRepository) ListComponents(ctx context.Context, includeDeprecated bool) ([]domain.Component, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT `+componentCols+`
		FROM architecture_components c
		WHERE ($1::boolean OR c.status = 'active')
		ORDER BY c.slug ASC
	`, includeDeprecated)
	if err != nil {
		return nil, fmt.Errorf("list architecture components: %w", err)
	}
	defer rows.Close()

	out := make([]domain.Component, 0)
	for rows.Next() {
		c, err := scanComponent(rows)
		if err != nil {
			return nil, fmt.Errorf("scan architecture component: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *PostgresRepository) ListComponentsWithStrokes(ctx context.Context, includeDeprecated bool) ([]domain.ComponentWithStrokes, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT `+componentCols+`, r.revision, r.strokes, r.content_hash, r.published_at
		FROM architecture_components c
		JOIN architecture_component_revisions r
			ON r.slug = c.slug AND r.revision = c.latest_revision
		WHERE ($1::boolean OR c.status = 'active')
		ORDER BY c.slug ASC
	`, includeDeprecated)
	if err != nil {
		return nil, fmt.Errorf("list architecture components with strokes: %w", err)
	}
	defer rows.Close()

	out := make([]domain.ComponentWithStrokes, 0)
	for rows.Next() {
		item, err := scanComponentWithStrokes(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *PostgresRepository) GetComponentLatest(ctx context.Context, slug string) (*domain.ComponentWithStrokes, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT `+componentCols+`, r.revision, r.strokes, r.content_hash, r.published_at
		FROM architecture_components c
		JOIN architecture_component_revisions r
			ON r.slug = c.slug AND r.revision = c.latest_revision
		WHERE c.slug = $1
	`, slug)
	item, err := scanComponentWithStrokes(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get latest component: %w", err)
	}
	return &item, nil
}

func (r *PostgresRepository) GetComponentRevision(ctx context.Context, slug string, revision int) (*domain.ComponentWithStrokes, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT `+componentCols+`, r.revision, r.strokes, r.content_hash, r.published_at
		FROM architecture_components c
		JOIN architecture_component_revisions r
			ON r.slug = c.slug AND r.revision = $2
		WHERE c.slug = $1
	`, slug, revision)
	item, err := scanComponentWithStrokes(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrRevisionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get component revision: %w", err)
	}
	return &item, nil
}

func (r *PostgresRepository) GetComponentBatch(ctx context.Context, refs []domain.ComponentRef) (map[string]domain.ComponentWithStrokes, []string, error) {
	slugs := make([]string, len(refs))
	revs := make([]int32, len(refs))
	for i, ref := range refs {
		slugs[i] = ref.Slug
		revs[i] = int32(ref.Revision)
	}
	rows, err := r.pool.Query(ctx, `
		SELECT req.req_slug, req.req_rev,
			`+componentCols+`, r.revision, r.strokes, r.content_hash, r.published_at
		FROM unnest($1::text[], $2::integer[]) AS req(req_slug, req_rev)
		JOIN architecture_components c ON c.slug = req.req_slug
		JOIN architecture_component_revisions r
			ON r.slug = c.slug
			AND r.revision = CASE WHEN req.req_rev = 0 THEN c.latest_revision ELSE req.req_rev END
	`, slugs, revs)
	if err != nil {
		return nil, nil, fmt.Errorf("batch fetch architecture components: %w", err)
	}
	defer rows.Close()

	resolved := make(map[string]domain.ComponentWithStrokes, len(refs))
	for rows.Next() {
		var reqSlug string
		var reqRev int
		var item domain.ComponentWithStrokes
		var rawStrokes []byte
		if err := rows.Scan(
			&reqSlug, &reqRev,
			&item.Slug, &item.Label, &item.Description, &item.Category, &item.Provider, &item.Kind,
			&item.Keywords, &item.Aliases, &item.DefaultWidth, &item.DefaultHeight,
			&item.Status, &item.Featured, &item.LatestRevision, &item.CreatedAt, &item.UpdatedAt,
			&item.Revision, &rawStrokes, &item.ContentHash, &item.PublishedAt,
		); err != nil {
			return nil, nil, fmt.Errorf("scan batch component: %w", err)
		}
		if item.Keywords == nil {
			item.Keywords = []string{}
		}
		if item.Aliases == nil {
			item.Aliases = []string{}
		}
		if err := json.Unmarshal(rawStrokes, &item.Strokes); err != nil {
			return nil, nil, fmt.Errorf("decode batch strokes for %s@%d: %w", item.Slug, item.Revision, err)
		}
		key := domain.ComponentRef{Slug: reqSlug, Revision: reqRev}.CanonicalKey()
		resolved[key] = item
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	missing := make([]string, 0)
	for _, ref := range refs {
		key := ref.CanonicalKey()
		if _, ok := resolved[key]; !ok {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	return resolved, missing, nil
}

func (r *PostgresRepository) CreateComponent(ctx context.Context, actorID string, input domain.CreateComponentInput, contentHash string) (*domain.ComponentWithStrokes, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create component tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if err := ensureNonAnonymousAdmin(ctx, tx, actorID); err != nil {
		return nil, err
	}

	strokesJSON, err := json.Marshal(input.Strokes)
	if err != nil {
		return nil, fmt.Errorf("marshal strokes: %w", err)
	}

	var comp domain.Component
	err = tx.QueryRow(ctx, `
		INSERT INTO architecture_components (
			slug, label, description, category, provider, kind,
			keywords, aliases, default_width, default_height,
			status, featured, latest_revision
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10,
			'active', $11, 1
		)
		RETURNING slug, label, description, category, provider, kind,
			keywords, aliases, default_width, default_height,
			status, featured, latest_revision, created_at, updated_at
	`, input.Slug, input.Label, input.Description, input.Category, input.Provider, input.Kind,
		input.Keywords, input.Aliases, input.DefaultWidth, input.DefaultHeight, input.Featured,
	).Scan(
		&comp.Slug, &comp.Label, &comp.Description, &comp.Category, &comp.Provider, &comp.Kind,
		&comp.Keywords, &comp.Aliases, &comp.DefaultWidth, &comp.DefaultHeight,
		&comp.Status, &comp.Featured, &comp.LatestRevision, &comp.CreatedAt, &comp.UpdatedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, domain.ErrConflict
		}
		return nil, fmt.Errorf("insert architecture component: %w", err)
	}

	var publishedAt = comp.CreatedAt
	err = tx.QueryRow(ctx, `
		INSERT INTO architecture_component_revisions (slug, revision, strokes, content_hash, published_by)
		VALUES ($1, 1, $2::jsonb, $3, $4)
		RETURNING published_at
	`, comp.Slug, strokesJSON, contentHash, actorID).Scan(&publishedAt)
	if err != nil {
		return nil, fmt.Errorf("insert initial component revision: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create component: %w", err)
	}
	return &domain.ComponentWithStrokes{
		Component:   comp,
		Revision:    1,
		Strokes:     input.Strokes,
		ContentHash: contentHash,
		PublishedAt: publishedAt,
	}, nil
}

func (r *PostgresRepository) PublishRevision(ctx context.Context, actorID string, slug string, strokes domain.Sketch, contentHash string) (*domain.ComponentWithStrokes, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin publish revision tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if err := ensureNonAnonymousAdmin(ctx, tx, actorID); err != nil {
		return nil, err
	}

	var comp domain.Component
	err = tx.QueryRow(ctx, `
		SELECT slug, label, description, category, provider, kind,
			keywords, aliases, default_width, default_height,
			status, featured, latest_revision, created_at, updated_at
		FROM architecture_components
		WHERE slug = $1
		FOR UPDATE
	`, slug).Scan(
		&comp.Slug, &comp.Label, &comp.Description, &comp.Category, &comp.Provider, &comp.Kind,
		&comp.Keywords, &comp.Aliases, &comp.DefaultWidth, &comp.DefaultHeight,
		&comp.Status, &comp.Featured, &comp.LatestRevision, &comp.CreatedAt, &comp.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock component for publish: %w", err)
	}

	strokesJSON, err := json.Marshal(strokes)
	if err != nil {
		return nil, fmt.Errorf("marshal revision strokes: %w", err)
	}

	nextRev := comp.LatestRevision + 1
	var publishedAt = comp.UpdatedAt
	err = tx.QueryRow(ctx, `
		INSERT INTO architecture_component_revisions (slug, revision, strokes, content_hash, published_by)
		VALUES ($1, $2, $3::jsonb, $4, $5)
		RETURNING published_at
	`, slug, nextRev, strokesJSON, contentHash, actorID).Scan(&publishedAt)
	if err != nil {
		return nil, fmt.Errorf("insert component revision: %w", err)
	}

	err = tx.QueryRow(ctx, `
		UPDATE architecture_components
		SET latest_revision = $2, updated_at = now()
		WHERE slug = $1
		RETURNING latest_revision, updated_at
	`, slug, nextRev).Scan(&comp.LatestRevision, &comp.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("update component latest revision: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit publish revision: %w", err)
	}
	return &domain.ComponentWithStrokes{
		Component:   comp,
		Revision:    nextRev,
		Strokes:     strokes,
		ContentHash: contentHash,
		PublishedAt: publishedAt,
	}, nil
}

func (r *PostgresRepository) UpdateComponent(ctx context.Context, actorID string, slug string, input domain.UpdateComponentInput) (*domain.Component, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update component tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if err := ensureNonAnonymousAdmin(ctx, tx, actorID); err != nil {
		return nil, err
	}

	row := tx.QueryRow(ctx, `
		UPDATE architecture_components c SET
			label = COALESCE($2, c.label),
			description = COALESCE($3, c.description),
			category = COALESCE($4, c.category),
			provider = COALESCE($5, c.provider),
			keywords = COALESCE($6, c.keywords),
			aliases = COALESCE($7, c.aliases),
			default_width = COALESCE($8, c.default_width),
			default_height = COALESCE($9, c.default_height),
			status = COALESCE($10, c.status),
			featured = COALESCE($11, c.featured),
			updated_at = now()
		WHERE c.slug = $1
		RETURNING `+componentCols,
		slug, input.Label, input.Description, input.Category, input.Provider,
		input.Keywords, input.Aliases, input.DefaultWidth, input.DefaultHeight,
		input.Status, input.Featured,
	)
	comp, err := scanComponent(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("update architecture component: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update component: %w", err)
	}
	return &comp, nil
}

func (r *PostgresRepository) ExportAll(ctx context.Context) ([]domain.PackComponent, error) {
	components, err := r.ListComponents(ctx, true)
	if err != nil {
		return nil, err
	}
	rows, err := r.pool.Query(ctx, `
		SELECT slug, revision, strokes, content_hash
		FROM architecture_component_revisions
		ORDER BY slug ASC, revision ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("export component revisions: %w", err)
	}
	defer rows.Close()

	revMap := make(map[string][]domain.PackRevision, len(components))
	for rows.Next() {
		var slug, hash string
		var rev int
		var rawStrokes []byte
		if err := rows.Scan(&slug, &rev, &rawStrokes, &hash); err != nil {
			return nil, fmt.Errorf("scan export revision: %w", err)
		}
		var strokes domain.Sketch
		if err := json.Unmarshal(rawStrokes, &strokes); err != nil {
			return nil, fmt.Errorf("decode export strokes for %s@%d: %w", slug, rev, err)
		}
		revMap[slug] = append(revMap[slug], domain.PackRevision{
			Revision:    rev,
			ContentHash: hash,
			Strokes:     strokes,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]domain.PackComponent, 0, len(components))
	for _, c := range components {
		out = append(out, domain.PackComponent{
			Slug:          c.Slug,
			Label:         c.Label,
			Description:   c.Description,
			Category:      c.Category,
			Provider:      c.Provider,
			Kind:          c.Kind,
			Keywords:      c.Keywords,
			Aliases:       c.Aliases,
			DefaultWidth:  c.DefaultWidth,
			DefaultHeight: c.DefaultHeight,
			Status:        c.Status,
			Featured:      c.Featured,
			Revisions:     revMap[c.Slug],
		})
	}
	return out, nil
}

func (r *PostgresRepository) SyncPackComponent(ctx context.Context, pack domain.PackComponent, strict bool) (domain.SyncComponentResult, error) {
	result := domain.SyncComponentResult{Slug: pack.Slug}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return result, fmt.Errorf("begin sync tx: %w", err)
	}
	defer tx.Rollback(ctx)

	maxPackRev := pack.Revisions[len(pack.Revisions)-1].Revision
	tag, err := tx.Exec(ctx, `
		INSERT INTO architecture_components (
			slug, label, description, category, provider, kind,
			keywords, aliases, default_width, default_height,
			status, featured, latest_revision
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10,
			$11, $12, $13
		)
		ON CONFLICT (slug) DO UPDATE SET
			label = EXCLUDED.label,
			description = EXCLUDED.description,
			category = EXCLUDED.category,
			provider = EXCLUDED.provider,
			kind = EXCLUDED.kind,
			keywords = EXCLUDED.keywords,
			aliases = EXCLUDED.aliases,
			default_width = EXCLUDED.default_width,
			default_height = EXCLUDED.default_height,
			status = EXCLUDED.status,
			featured = EXCLUDED.featured,
			latest_revision = GREATEST(architecture_components.latest_revision, EXCLUDED.latest_revision),
			updated_at = now()
	`, pack.Slug, pack.Label, pack.Description, pack.Category, pack.Provider, pack.Kind,
		pack.Keywords, pack.Aliases, pack.DefaultWidth, pack.DefaultHeight,
		pack.Status, pack.Featured, maxPackRev)
	if err != nil {
		return result, fmt.Errorf("upsert component %s: %w", pack.Slug, err)
	}
	result.MetadataUpserted = tag.RowsAffected() == 1

	for _, rev := range pack.Revisions {
		var existingHash string
		err := tx.QueryRow(ctx, `
			SELECT content_hash FROM architecture_component_revisions
			WHERE slug = $1 AND revision = $2
		`, pack.Slug, rev.Revision).Scan(&existingHash)
		if err == nil {
			if strict && existingHash != rev.ContentHash {
				return result, fmt.Errorf("%w: %s@%d (db=%s pack=%s)", domain.ErrRevisionHashMismatch, pack.Slug, rev.Revision, existingHash, rev.ContentHash)
			}
			result.RevisionsSkipped++
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return result, fmt.Errorf("check existing revision %s@%d: %w", pack.Slug, rev.Revision, err)
		}

		strokesJSON, err := json.Marshal(rev.Strokes)
		if err != nil {
			return result, err
		}
		ins, err := tx.Exec(ctx, `
			INSERT INTO architecture_component_revisions (slug, revision, strokes, content_hash)
			VALUES ($1, $2, $3::jsonb, $4)
			ON CONFLICT (slug, revision) DO NOTHING
		`, pack.Slug, rev.Revision, strokesJSON, rev.ContentHash)
		if err != nil {
			return result, fmt.Errorf("insert revision %s@%d: %w", pack.Slug, rev.Revision, err)
		}
		if ins.RowsAffected() == 1 {
			result.RevisionsInserted++
		} else {
			result.RevisionsSkipped++
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return result, fmt.Errorf("commit sync %s: %w", pack.Slug, err)
	}
	return result, nil
}
