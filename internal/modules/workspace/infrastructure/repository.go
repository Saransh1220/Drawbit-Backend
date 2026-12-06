package infrastructure

import (
	"context"
	"errors"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/workspace/application"
	"github.com/drawbit/backend/internal/modules/workspace/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type database interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
	Begin(context.Context) (pgx.Tx, error)
}
type Repository struct{ db database }

func New(pool *pgxpool.Pool) Repository { return Repository{db: pool} }
func (r Repository) Transact(ctx context.Context, run func(application.Store) error) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if err = run(Repository{db: tx}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (r Repository) Account(ctx context.Context, id string, lock bool) (*auth.User, error) {
	query := `SELECT id,display_name,is_anonymous,subscription_tier,subscription_status FROM users WHERE id=$1`
	if lock {
		query += " FOR NO KEY UPDATE"
	}
	var user auth.User
	err := r.db.QueryRow(ctx, query, id).Scan(&user.ID, &user.DisplayName, &user.IsAnonymous, &user.SubscriptionTier, &user.SubscriptionStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &user, err
}

const workspaceColumns = `w.id,w.name,w.owner_id,coalesce(w.description,''),coalesce(w.color,'#2563eb'),
 CASE WHEN w.owner_id=$1 THEN 'owner' ELSE m.role END,
 EXISTS (SELECT 1 FROM users owner WHERE owner.id=w.owner_id AND NOT owner.is_anonymous
  AND owner.subscription_tier='Plus' AND owner.subscription_status IN ('active','trialing')),
 (SELECT count(*)::int FROM workspace_members active WHERE active.workspace_id=w.id AND active.status='active'),
 (extract(epoch FROM w.created_at)*1000)::bigint,(extract(epoch FROM w.updated_at)*1000)::bigint`
const membership = ` LEFT JOIN workspace_members m ON m.workspace_id=w.id AND m.user_id=$1 AND m.status='active' AND m.role IN ('admin','member') `
const visible = `(w.owner_id=$1 OR m.user_id IS NOT NULL)`

func scanWorkspace(row pgx.Row) (w domain.Workspace, err error) {
	err = row.Scan(&w.ID, &w.Name, &w.OwnerID, &w.Description, &w.Color, &w.Role, &w.CanEditCanvases, &w.MemberCount, &w.CreatedAt, &w.UpdatedAt)
	return
}
func (r Repository) Workspace(ctx context.Context, actor, id string, lock bool) (domain.Workspace, error) {
	query := `SELECT ` + workspaceColumns + ` FROM workspaces w ` + membership + ` WHERE w.id=$2 AND ` + visible
	if lock {
		query += " FOR UPDATE OF w"
	}
	item, err := scanWorkspace(r.db.QueryRow(ctx, query, actor, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return item, api.NewNotFound("Workspace")
	}
	return item, err
}
func (r Repository) List(ctx context.Context, actor, after string, limit int) ([]domain.Workspace, error) {
	rows, err := r.db.Query(ctx, `SELECT `+workspaceColumns+` FROM workspaces w `+membership+` WHERE `+visible+`
 AND w.id>$2 ORDER BY w.id LIMIT $3`, actor, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Workspace, error) { return scanWorkspace(row) })
}

const folderColumns = `f.id,f.workspace_id,f.name,f.visibility,coalesce(f.color,'#2563eb'),f.created_by,
 (extract(epoch FROM f.created_at)*1000)::bigint,(extract(epoch FROM f.updated_at)*1000)::bigint`

func scanFolder(row pgx.Row) (f domain.Folder, err error) {
	err = row.Scan(&f.ID, &f.WorkspaceID, &f.Name, &f.Visibility, &f.Color, &f.CreatedBy, &f.CreatedAt, &f.UpdatedAt)
	return
}
func (r Repository) Folders(ctx context.Context, actor, id, after string, limit int) ([]domain.Folder, error) {
	rows, err := r.db.Query(ctx, `SELECT `+folderColumns+` FROM workspaces w JOIN folders f ON f.workspace_id=w.id `+membership+
		` WHERE w.id=$2 AND `+visible+` AND (w.owner_id=$1 OR f.visibility='public')
 AND f.id>$3 ORDER BY f.id LIMIT $4`, actor, id, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Folder, error) { return scanFolder(row) })
}
func (r Repository) InsertWorkspace(ctx context.Context, w domain.Workspace) (bool, error) {
	cmd, err := r.db.Exec(ctx, `INSERT INTO workspaces (id,name,owner_id,color,description) VALUES ($1,$2,$3,$4,$5) ON CONFLICT (id) DO NOTHING`, w.ID, w.Name, w.OwnerID, w.Color, w.Description)
	return cmd.RowsAffected() == 1, err
}
func (r Repository) InsertOwner(ctx context.Context, id, actor string) error {
	_, err := r.db.Exec(ctx, `INSERT INTO workspace_members (workspace_id,user_id,role) VALUES ($1,$2,'owner')`, id, actor)
	return err
}
func (r Repository) UpdateWorkspace(ctx context.Context, w domain.Workspace) error {
	_, err := r.db.Exec(ctx, `UPDATE workspaces SET name=$2,description=$3,color=$4,updated_at=clock_timestamp() WHERE id=$1`, w.ID, w.Name, w.Description, w.Color)
	return err
}
func (r Repository) Folder(ctx context.Context, id, folder string) (domain.Folder, error) {
	item, err := scanFolder(r.db.QueryRow(ctx, `SELECT `+folderColumns+` FROM folders f WHERE f.workspace_id=$1 AND f.id=$2 FOR UPDATE`, id, folder))
	if errors.Is(err, pgx.ErrNoRows) {
		return item, api.NewNotFound("Folder")
	}
	return item, err
}
func (r Repository) InsertFolder(ctx context.Context, f domain.Folder) (bool, error) {
	cmd, err := r.db.Exec(ctx, `INSERT INTO folders (id,workspace_id,name,visibility,color,created_by) VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (id) DO NOTHING`,
		f.ID, f.WorkspaceID, f.Name, f.Visibility, f.Color, f.CreatedBy)
	return cmd.RowsAffected() == 1, err
}
func (r Repository) UpdateFolder(ctx context.Context, f domain.Folder) error {
	cmd, err := r.db.Exec(ctx, `UPDATE folders f SET name=$3,visibility=$4,color=$5,updated_at=clock_timestamp()
 WHERE f.workspace_id=$1 AND f.id=$2 AND (f.visibility=$4 OR NOT EXISTS (SELECT 1 FROM drawings d WHERE d.folder_id=f.id))`,
		f.WorkspaceID, f.ID, f.Name, f.Visibility, f.Color)
	if err == nil && cmd.RowsAffected() == 0 {
		return api.NewConflict("Move the canvases before changing this folder’s visibility")
	}
	return err
}
func (r Repository) DeleteFolder(ctx context.Context, id, folder string) (bool, error) {
	cmd, err := r.db.Exec(ctx, `DELETE FROM folders f WHERE f.workspace_id=$1 AND f.id=$2
 AND NOT EXISTS (SELECT 1 FROM drawings d WHERE d.folder_id=f.id)`, id, folder)
	return cmd.RowsAffected() == 1, err
}
func (r Repository) Activity(ctx context.Context, w domain.Workspace, user *auth.User, event, target, name, kind string, visible bool) error {
	actorName := "Workspace member"
	if user.DisplayName != nil && *user.DisplayName != "" {
		actorName = *user.DisplayName
	}
	_, err := r.db.Exec(ctx, `INSERT INTO workspace_activities (id,workspace_id,type,actor_id,actor_name,target_id,target_name,target_type,team_visible)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, uuid.NewString(), w.ID, event, user.ID, actorName, target, name, kind, visible)
	return err
}
