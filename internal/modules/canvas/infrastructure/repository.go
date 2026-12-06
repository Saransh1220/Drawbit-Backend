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
const encrypted = metadata + `, workspace_id, folder_id, visibility, encryption_mode, folder_visibility, deleted_at,
	payload_revision, elements_encrypted, rest_key_id,
	coalesce(last_mutation_id::text, ''), coalesce(last_mutation_kind, ''), coalesce(last_mutation_actor_id, ''),
	coalesce(last_mutation_key_id, ''), last_mutation_mac, team_shared_since_revision`
const personalScope = `user_id = $1 AND workspace_id IS NULL AND folder_id IS NULL
	AND visibility = 'private' AND encryption_mode = 'rest' AND rest_cipher_format = '` + crypto.Format + `'`

const personal = personalScope + " AND deleted_at IS NULL"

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
		&d.WorkspaceID, &d.FolderID, &d.Visibility, &d.EncryptionMode, &d.FolderVisibility, &d.DeletedAt,
		&d.PayloadRevision, &d.Ciphertext, &d.KeyID, &d.Receipt.ID, &d.Receipt.Operation,
		&d.Receipt.ActorID, &d.Receipt.KeyID, &d.Receipt.MAC, &d.TeamSharedSinceRevision)...)
	return d, translate(err)
}

func (r *Repository) Open(ctx context.Context, owner, id string) (domain.Drawing, error) {
	return readDrawing(r.pool.QueryRow(ctx, "SELECT "+encrypted+" FROM drawings WHERE "+personal+" AND id = $2", owner, id))
}

func (t transaction) LockDrawing(ctx context.Context, owner, id string) (domain.Drawing, error) {
	return readDrawing(t.tx.QueryRow(ctx, "SELECT "+encrypted+" FROM drawings WHERE "+personal+" AND id = $2 FOR UPDATE", owner, id))
}

func (t transaction) LockLifecycleDrawing(ctx context.Context, owner, id string) (domain.Drawing, error) {
	return readDrawing(t.tx.QueryRow(ctx, "SELECT "+encrypted+" FROM drawings WHERE "+personalScope+" AND id = $2 FOR UPDATE", owner, id))
}

func (t transaction) ChangeLifecycle(ctx context.Context, d domain.Drawing, prior int64, deleting bool) (domain.Drawing, error) {
	scope := personal
	args := []any{d.OwnerID, d.ID, prior, d.Title, d.Revision, d.EditorName, d.Receipt.ID, d.Receipt.Operation,
		d.Receipt.KeyID, d.Receipt.MAC, deleting}
	if d.WorkspaceID != nil {
		scope = `user_id=$1 AND workspace_id=$12 AND folder_id=$13 AND deleted_at IS NULL`
		args = append(args, d.WorkspaceID, d.FolderID)
	}
	return readDrawing(t.tx.QueryRow(ctx, `UPDATE drawings SET title=$4, revision=$5,
		updated_at=greatest(statement_timestamp(), updated_at), updated_by=$1, updated_by_name=$6,
		updated_by_client_id=NULL, last_mutation_id=$7, last_mutation_kind=$8, last_mutation_actor_id=$1,
		last_mutation_key_id=$9, last_mutation_mac=$10,
		deleted_at=CASE WHEN $11 THEN greatest(statement_timestamp(), updated_at) ELSE NULL END,
		deleted_by=CASE WHEN $11 THEN $1 ELSE NULL END
		WHERE `+scope+` AND id=$2 AND revision=$3 RETURNING `+encrypted, args...))
}

func (t transaction) Insert(ctx context.Context, d domain.Drawing, client string) (domain.Drawing, error) {
	return readDrawing(t.tx.QueryRow(ctx, `
		WITH timestamp AS (SELECT clock_timestamp() AS now)
		INSERT INTO drawings (id, user_id, title, created_by, updated_by, created_by_name, updated_by_name,
			updated_by_client_id, elements_encrypted, rest_key_id, rest_cipher_format, last_mutation_id,
			last_mutation_kind, last_mutation_actor_id, last_mutation_mac, last_mutation_key_id, created_at, updated_at,
			workspace_id, folder_id, visibility, folder_visibility)
		SELECT $1, $2, $3, $14, $14, $4, $4, nullif($5, ''), $6, $7, $8, $9, 'create', $14, $10, $7, now, now, $11,$12,$13,$13
		FROM timestamp ON CONFLICT (id) DO NOTHING RETURNING `+encrypted,
		d.ID, d.OwnerID, d.Title, d.CreatorName, client, d.Ciphertext, d.KeyID, crypto.Format, d.Receipt.ID, d.Receipt.MAC,
		d.WorkspaceID, d.FolderID, d.Visibility, d.CreatorID))
}

func (t transaction) Save(ctx context.Context, d domain.Drawing, prior int64, client string, changed bool) (m domain.Metadata, err error) {
	err = t.tx.QueryRow(ctx, `UPDATE drawings SET
		revision = $4, payload_revision = $4, updated_at = greatest(clock_timestamp(), updated_at),
		updated_by = $1, updated_by_name = $5, updated_by_client_id = nullif($6, ''),
		elements_encrypted = $7, rest_key_id = $8,
		last_mutation_id = $9, last_mutation_kind = 'save', last_mutation_actor_id = $1,
		last_mutation_mac = $10, last_mutation_key_id = $8,
		checkpoint_due_at=CASE WHEN $11 THEN greatest(clock_timestamp(), updated_at)+make_interval(secs => $12)
			ELSE checkpoint_due_at END
		WHERE `+personal+` AND id = $2 AND revision = $3 RETURNING `+metadata,
		d.OwnerID, d.ID, prior, d.Revision, d.EditorName, client, d.Ciphertext, d.KeyID, d.Receipt.ID, d.Receipt.MAC,
		changed, domain.IdleCheckpointDelay.Seconds()).
		Scan(metadataFields(&m)...)
	return m, translate(err)
}

func (t transaction) InsertSnapshot(ctx context.Context, v domain.Version) error {
	_, err := t.tx.Exec(ctx, `INSERT INTO drawing_versions (
		id, drawing_id, title, actor_id, actor_name, reason, label, source_revision, created_at,
		elements_encrypted, rest_key_id, rest_cipher_format, e2ee_version, e2ee_alg,workspace_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, 2, 'AES-256-GCM-REST',$13)`,
		v.ID, v.DrawingID, v.Title, v.ActorID, v.ActorName, v.Reason, v.DisplayLabel(), v.SourceRevision,
		v.CreatedAt, v.Ciphertext, v.KeyID, crypto.Format, v.WorkspaceID)
	return err
}

func (r *Repository) List(ctx context.Context, owner string, q domain.PageQuery) ([]domain.Metadata, error) {
	var before *time.Time
	var id string
	if q.Before != nil {
		before, id = &q.Before.UpdatedAt, q.Before.ID
	}
	scope := personal
	if q.Deleted {
		scope = personalScope + " AND deleted_at IS NOT NULL"
	}
	rows, err := r.pool.Query(ctx, `SELECT `+metadata+` FROM drawings WHERE `+scope+`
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

const restVersion = `payload_mode = 'rest' AND rest_cipher_format = '` + crypto.Format + `' AND source_revision IS NOT NULL`

// Team snapshots are scoped to the workspace that wrote them and to the current
// owner of both the workspace and canvas. Membership alone never grants history.
const teamHistoryScope = `user_id=$1 AND workspace_id=$3
 AND encryption_mode='rest' AND rest_cipher_format='` + crypto.Format + `'
 AND EXISTS (SELECT 1 FROM workspaces w JOIN folders f ON f.workspace_id=w.id
  WHERE w.id=drawings.workspace_id AND w.owner_id=$1 AND f.id=drawings.folder_id)`
const historyScope = `(($3::varchar='' AND ` + personalScope + `) OR ($3<>'' AND ` + teamHistoryScope + `))`

func (r *Repository) TeamHistoryDrawing(ctx context.Context, owner, workspace, id string) (domain.Drawing, error) {
	return readDrawing(r.pool.QueryRow(ctx, "SELECT "+encrypted+" FROM drawings WHERE "+teamHistoryScope+
		" AND id=$2 AND deleted_at IS NOT NULL", owner, id, workspace))
}

func (r *Repository) ReadVersion(ctx context.Context, owner, workspace, drawingID, versionID string) (v domain.Version, err error) {
	v.ID, v.DrawingID = versionID, drawingID
	err = r.pool.QueryRow(ctx, `SELECT v.title, v.actor_name, v.reason, v.label, v.created_at, v.rest_key_id,
		v.elements_encrypted, v.source_revision FROM drawing_versions v
		WHERE v.drawing_id=$2 AND v.id=$4 AND v.workspace_id IS NOT DISTINCT FROM nullif($3,'') AND `+restVersion+`
		AND EXISTS (SELECT 1 FROM drawings WHERE `+historyScope+` AND id=v.drawing_id)`,
		owner, drawingID, workspace, versionID).Scan(&v.Title, &v.ActorName, &v.Reason, &v.Label, &v.CreatedAt, &v.KeyID,
		&v.Ciphertext, &v.SourceRevision)
	return v, translate(err)
}

func (r *Repository) History(ctx context.Context, owner, workspace, id, after string, limit int) ([]domain.Version, error) {
	var allowed bool
	err := r.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM drawings WHERE "+historyScope+" AND id=$2)", owner, id, workspace).Scan(&allowed)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, application.ErrMissing
	}
	var before *time.Time
	var revision int64
	if after != "" {
		err = r.pool.QueryRow(ctx, `SELECT v.created_at, v.source_revision FROM drawing_versions v
			WHERE v.drawing_id=$2 AND v.id=$4 AND v.workspace_id IS NOT DISTINCT FROM nullif($3,'') AND `+restVersion+`
			AND EXISTS (SELECT 1 FROM drawings WHERE `+historyScope+` AND id=v.drawing_id)`,
			owner, id, workspace, after).Scan(&before, &revision)
		if err != nil {
			return nil, translate(err)
		}
	}
	rows, err := r.pool.Query(ctx, `SELECT v.id, v.title, v.actor_name, v.reason, v.label, v.source_revision, v.created_at
		FROM drawing_versions v WHERE v.drawing_id=$2 AND v.workspace_id IS NOT DISTINCT FROM nullif($3,'') AND `+restVersion+`
		AND EXISTS (SELECT 1 FROM drawings WHERE `+historyScope+` AND id=v.drawing_id)
		AND ($4::timestamptz IS NULL OR (v.created_at, v.source_revision, v.id) < ($4, $5, $6))
		ORDER BY v.created_at DESC, v.source_revision DESC, v.id DESC LIMIT $7`, owner, id, workspace, before, revision, after, limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.Version, 0, limit+1)
	for rows.Next() {
		v := domain.Version{DrawingID: id}
		if err := rows.Scan(&v.ID, &v.Title, &v.ActorName, &v.Reason, &v.Label, &v.SourceRevision, &v.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, v)
	}
	return items, rows.Err()
}

func (t transaction) FindVersion(ctx context.Context, drawingID, versionID string) (v domain.Version, err error) {
	v.ID, v.DrawingID = versionID, drawingID
	err = t.tx.QueryRow(ctx, `SELECT title, rest_key_id, elements_encrypted, source_revision, reason, label, actor_name, created_at, workspace_id FROM drawing_versions
		WHERE drawing_id=$1 AND id=$2 AND `+restVersion, drawingID, versionID).
		Scan(&v.Title, &v.KeyID, &v.Ciphertext, &v.SourceRevision, &v.Reason, &v.Label, &v.ActorName, &v.CreatedAt, &v.WorkspaceID)
	return v, translate(err)
}

func (t transaction) LastCheckpoint(ctx context.Context, id string) (time.Time, error) {
	var last time.Time
	err := t.tx.QueryRow(ctx, `SELECT created_at FROM drawing_versions WHERE drawing_id=$1 AND workspace_id IS NOT DISTINCT FROM (SELECT workspace_id FROM drawings WHERE id=$1) AND `+restVersion+
		` ORDER BY created_at DESC, id DESC LIMIT 1`, id).Scan(&last)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	}
	return last, err
}

func (t transaction) ScheduleCheckpoint(ctx context.Context, meta domain.Metadata, due *time.Time) error {
	_, err := t.tx.Exec(ctx, "UPDATE drawings SET checkpoint_due_at=$3 WHERE user_id=$1 AND id=$2", meta.OwnerID, meta.ID, due)
	return err
}

func (t transaction) LockDueDrawing(ctx context.Context, owner, id string) (domain.Drawing, error) {
	return readDrawing(t.tx.QueryRow(ctx, "SELECT "+encrypted+" FROM drawings WHERE "+personal+
		" AND id=$2 AND checkpoint_due_at <= statement_timestamp() FOR UPDATE SKIP LOCKED", owner, id))
}

func (r *Repository) DueCheckpoints(ctx context.Context, limit int) ([]domain.DueCheckpoint, error) {
	rows, err := r.pool.Query(ctx, `SELECT d.user_id,d.id,d.workspace_id FROM drawings d
		JOIN users u ON u.id = d.user_id
		WHERE d.checkpoint_due_at <= statement_timestamp() AND d.deleted_at IS NULL
		  AND NOT u.is_anonymous AND u.subscription_tier=$2 AND u.subscription_status IN ($3,$4)
		  AND (d.workspace_id IS NULL OR EXISTS (SELECT 1 FROM workspaces w JOIN folders f ON f.workspace_id=w.id
		    WHERE w.id=d.workspace_id AND w.owner_id=d.user_id AND f.id=d.folder_id))
		ORDER BY d.checkpoint_due_at, d.id LIMIT $1`, limit, auth.TierPlus, auth.StatusActive, auth.StatusTrialing)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.DueCheckpoint, 0, limit)
	for rows.Next() {
		var item domain.DueCheckpoint
		if err := rows.Scan(&item.OwnerID, &item.CanvasID, &item.WorkspaceID); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (t transaction) RestoreDrawing(ctx context.Context, d domain.Drawing, prior int64) (m domain.Metadata, err error) {
	scope := personalScope
	args := []any{d.OwnerID, d.ID, prior, d.Title, d.Revision, d.EditorName, d.Ciphertext, d.KeyID, d.Receipt.ID, d.Receipt.MAC}
	if d.WorkspaceID != nil {
		scope = "user_id=$1 AND workspace_id=$11 AND folder_id=$12"
		args = append(args, d.WorkspaceID, d.FolderID)
	}
	err = t.tx.QueryRow(ctx, `UPDATE drawings SET title=$4, revision=$5, payload_revision=$5,
		updated_at=greatest(statement_timestamp(), updated_at), updated_by=$1, updated_by_name=$6,
		updated_by_client_id=NULL, elements_encrypted=$7, rest_key_id=$8,
		last_mutation_id=$9, last_mutation_kind='restore', last_mutation_actor_id=$1, last_mutation_key_id=$8,
		last_mutation_mac=$10, deleted_at=NULL, deleted_by=NULL
		WHERE `+scope+` AND id=$2 AND revision=$3 RETURNING `+metadata, args...).
		Scan(metadataFields(&m)...)
	return m, translate(err)
}
