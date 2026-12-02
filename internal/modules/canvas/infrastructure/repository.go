package infrastructure

import (
	"context"
	"errors"
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	"github.com/drawbit/backend/internal/shared/crypto"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const metadata = "id, user_id, created_by, title, created_by_name, updated_by_name, revision, created_at, updated_at"
const encrypted = metadata + `, workspace_id, folder_id, visibility, encryption_mode, deleted_at,
	payload_revision, elements_encrypted, rest_key_id,
	coalesce(last_mutation_id::text, ''), coalesce(last_mutation_kind, ''), coalesce(last_mutation_actor_id, ''),
	coalesce(last_mutation_key_id, ''), last_mutation_mac`
const personal = `user_id = $1 AND workspace_id IS NULL AND folder_id IS NULL AND deleted_at IS NULL
	AND visibility = 'private' AND encryption_mode = 'rest' AND rest_cipher_format = '` + crypto.Format + `'`

type Repository struct{ pool *pgxpool.Pool }
type transaction struct{ tx pgx.Tx }

func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

type queryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func readAccount(ctx context.Context, db queryer, query, id string) (*auth.User, error) {
	account := &auth.User{ID: id}
	err := db.QueryRow(ctx, query, id).Scan(&account.IsAnonymous, &account.SubscriptionTier, &account.SubscriptionStatus, &account.DisplayName)
	return account, translate(err)
}

const accountQuery = `SELECT is_anonymous, subscription_tier, subscription_status, display_name FROM users WHERE id = $1`

func (r *Repository) ReadCanvasAccount(ctx context.Context, id string) (*auth.User, error) {
	return readAccount(ctx, r.pool, accountQuery, id)
}

func (t transaction) LockAccount(ctx context.Context, id string) (*auth.User, error) {
	return readAccount(ctx, t.tx, accountQuery+" FOR SHARE", id)
}

func (r *Repository) Transact(ctx context.Context, fn func(application.Transaction) error) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error { return fn(transaction{tx: tx}) })
}

func translate(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return application.ErrMissing
	}
	return err
}

func metadataFields(m *domain.Metadata) []any {
	return []any{&m.ID, &m.OwnerID, &m.CreatorID, &m.Title, &m.CreatorName, &m.EditorName, &m.Revision, &m.CreatedAt, &m.UpdatedAt}
}

func readDrawing(row pgx.Row) (d domain.Drawing, err error) {
	err = row.Scan(append(metadataFields(&d.Metadata),
		&d.WorkspaceID, &d.FolderID, &d.Visibility, &d.EncryptionMode, &d.DeletedAt,
		&d.PayloadRevision, &d.Ciphertext, &d.KeyID, &d.Receipt.ID, &d.Receipt.Operation,
		&d.Receipt.ActorID, &d.Receipt.KeyID, &d.Receipt.MAC)...)
	return d, translate(err)
}

func (r *Repository) Open(ctx context.Context, owner, id string) (domain.Drawing, error) {
	return readDrawing(r.pool.QueryRow(ctx, "SELECT "+encrypted+" FROM drawings WHERE "+personal+" AND id = $2", owner, id))
}

func (t transaction) LockDrawing(ctx context.Context, owner, id string) (domain.Drawing, error) {
	return readDrawing(t.tx.QueryRow(ctx, "SELECT "+encrypted+" FROM drawings WHERE "+personal+" AND id = $2 FOR UPDATE", owner, id))
}

func (t transaction) Insert(ctx context.Context, d domain.Drawing, client string) (domain.Drawing, error) {
	return readDrawing(t.tx.QueryRow(ctx, `
		WITH timestamp AS (SELECT clock_timestamp() AS now)
		INSERT INTO drawings (id, user_id, title, created_by, updated_by, created_by_name, updated_by_name,
			updated_by_client_id, elements_encrypted, rest_key_id, rest_cipher_format, last_mutation_id,
			last_mutation_kind, last_mutation_actor_id, last_mutation_mac, last_mutation_key_id, created_at, updated_at)
		SELECT $1, $2, $3, $2, $2, $4, $4, nullif($5, ''), $6, $7, $8, $9, 'create', $2, $10, $7, now, now
		FROM timestamp ON CONFLICT (id) DO NOTHING RETURNING `+encrypted,
		d.ID, d.OwnerID, d.Title, d.CreatorName, client, d.Ciphertext, d.KeyID, crypto.Format, d.Receipt.ID, d.Receipt.MAC))
}

func (t transaction) Save(ctx context.Context, d domain.Drawing, prior int64, client string) (m domain.Metadata, err error) {
	err = t.tx.QueryRow(ctx, `UPDATE drawings SET
		revision = $4, payload_revision = $4, updated_at = greatest(clock_timestamp(), updated_at),
		updated_by = $1, updated_by_name = $5, updated_by_client_id = nullif($6, ''),
		elements_encrypted = $7, rest_key_id = $8,
		last_mutation_id = $9, last_mutation_kind = 'save', last_mutation_actor_id = $1,
		last_mutation_mac = $10, last_mutation_key_id = $8
		WHERE `+personal+` AND id = $2 AND revision = $3 RETURNING `+metadata,
		d.OwnerID, d.ID, prior, d.Revision, d.EditorName, client, d.Ciphertext, d.KeyID, d.Receipt.ID, d.Receipt.MAC).
		Scan(metadataFields(&m)...)
	return m, translate(err)
}

func (t transaction) LastSnapshot(ctx context.Context, id string) (time.Time, error) {
	var last time.Time
	err := t.tx.QueryRow(ctx, `SELECT created_at FROM drawing_versions
		WHERE drawing_id = $1 AND reason IN ('create', 'autosave') AND source_revision IS NOT NULL
		ORDER BY created_at DESC LIMIT 1`, id).Scan(&last)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	}
	return last, err
}

func (t transaction) InsertSnapshot(ctx context.Context, v domain.Version) error {
	_, err := t.tx.Exec(ctx, `INSERT INTO drawing_versions (
		id, drawing_id, title, actor_id, actor_name, reason, label, source_revision, created_at,
		elements_encrypted, rest_key_id, rest_cipher_format, e2ee_version, e2ee_alg)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, 2, 'AES-256-GCM-REST')`,
		v.ID, v.DrawingID, v.Title, v.ActorID, v.ActorName, v.Reason, v.Reason.Label(), v.SourceRevision,
		v.CreatedAt, v.Ciphertext, v.KeyID, crypto.Format)
	return err
}

func (r *Repository) List(ctx context.Context, owner string, q domain.PageQuery) ([]domain.Metadata, error) {
	var before *time.Time
	var id string
	if q.Before != nil {
		before, id = &q.Before.UpdatedAt, q.Before.ID
	}
	rows, err := r.pool.Query(ctx, `SELECT `+metadata+` FROM drawings WHERE `+personal+`
		AND ($2 = '' OR strpos(lower(title), lower($2)) > 0)
		AND ($3::timestamptz IS NULL OR updated_at >= $3)
		AND ($4::timestamptz IS NULL OR (updated_at, id) < ($4, $5))
		ORDER BY updated_at DESC, id DESC LIMIT $6`, owner, q.Search, q.RecentSince, before, id, q.Limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.Metadata, 0, q.Limit+1)
	for rows.Next() {
		var item domain.Metadata
		if err := rows.Scan(metadataFields(&item)...); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
