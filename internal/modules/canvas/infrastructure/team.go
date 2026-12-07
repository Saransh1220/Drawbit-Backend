package infrastructure

import (
	"context"
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	"github.com/drawbit/backend/internal/shared/crypto"
	"github.com/jackc/pgx/v5"
)

const teamWorkspace = ` FROM workspaces w
 JOIN users actor ON actor.id=$1 AND NOT actor.is_anonymous
 LEFT JOIN workspace_members m ON m.workspace_id=w.id AND m.user_id=actor.id
   AND m.status='active' AND m.role IN ('admin','member')`

const teamMembership = `w.id=$2 AND (w.owner_id=$1 OR m.user_id IS NOT NULL)`

// A private folder cannot be made visible through canvas metadata. A private
// flag on an older canvas also stays private until a placement write sets it.
const teamCanvasScope = teamWorkspace + `
 JOIN drawings d ON d.workspace_id=w.id
 JOIN folders f ON f.id=d.folder_id AND f.workspace_id=w.id
 WHERE ` + teamMembership + `
 AND (w.owner_id=$1 OR (f.visibility='public' AND d.visibility='public' AND d.folder_visibility='public'))
 AND d.encryption_mode='rest' AND d.rest_cipher_format='` + crypto.Format + `'
 AND d.elements_encrypted IS NOT NULL AND d.rest_key_id IS NOT NULL`

const teamCanvas = teamCanvasScope + " AND d.deleted_at IS NULL"

const teamMetadataColumns = `d.id,d.user_id,d.created_by,d.title,d.created_by_name,d.updated_by_name,
 d.revision,d.created_at,d.updated_at,w.id,f.id,
 CASE WHEN f.visibility='public' AND d.visibility='public' AND d.folder_visibility='public'
      THEN 'public' ELSE 'private' END`

func teamMetadataFields(item *domain.TeamMetadata) []any {
	return append(metadataFields(&item.Metadata), &item.WorkspaceID, &item.FolderID, &item.Visibility)
}

func (r *Repository) OpenTeam(ctx context.Context, actor, workspace, id string) (meta domain.TeamMetadata, drawing domain.Drawing, err error) {
	err = r.pool.QueryRow(ctx, `SELECT `+teamMetadataColumns+`,d.payload_revision,d.elements_encrypted,d.rest_key_id`+
		teamCanvas+` AND d.id=$3`, actor, workspace, id).
		Scan(append(teamMetadataFields(&meta), &drawing.PayloadRevision, &drawing.Ciphertext, &drawing.KeyID)...)
	drawing.Metadata = meta.Metadata
	return meta, drawing, translate(err)
}

func (r *Repository) ListTeam(ctx context.Context, actor, workspace, folder string, q domain.PageQuery) ([]domain.TeamMetadata, error) {
	var before *time.Time
	var id string
	if q.Before != nil {
		before, id = &q.Before.UpdatedAt, q.Before.ID
	}
	scope := teamCanvas
	if q.Deleted {
		scope = teamCanvasScope + " AND w.owner_id=$1 AND d.user_id=$1 AND d.deleted_at IS NOT NULL"
	}
	rows, err := r.pool.Query(ctx, `SELECT `+teamMetadataColumns+scope+`
 AND ($3='' OR f.id=$3)
 AND ($4='' OR strpos(lower(d.title),lower($4))>0)
 AND ($5::timestamptz IS NULL OR d.updated_at >= $5)
 AND ($6::timestamptz IS NULL OR (d.updated_at,d.id)<($6,$7))
 ORDER BY d.updated_at DESC,d.id DESC LIMIT $8`,
		actor, workspace, folder, q.Search, q.RecentSince, before, id, q.Limit+1)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (item domain.TeamMetadata, err error) {
		err = row.Scan(teamMetadataFields(&item)...)
		return item, err
	})
	if err != nil || len(items) > 0 {
		return items, err
	}
	// Empty results are valid for a visible workspace and folder.
	var allowed bool
	err = r.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1`+teamWorkspace+` WHERE `+teamMembership+`
 AND (NOT $4::boolean OR w.owner_id=$1) AND ($3='' OR EXISTS (SELECT 1 FROM folders f WHERE f.id=$3 AND f.workspace_id=w.id
 AND (w.owner_id=$1 OR f.visibility='public'))))`, actor, workspace, folder, q.Deleted).Scan(&allowed)
	if err == nil && !allowed {
		err = application.ErrMissing
	}
	return items, err
}

func (r *Repository) LiveTeamAccess(ctx context.Context, actor, workspace, canvas string) (revision int64, name string, err error) {
	var tier auth.SubscriptionTier
	var status auth.SubscriptionStatus
	var anonymous bool
	err = r.pool.QueryRow(ctx, `SELECT d.revision,coalesce(nullif(left(actor.display_name,80),''),'Workspace member'),
		payer.subscription_tier,payer.subscription_status,payer.is_anonymous`+teamWorkspace+
		` JOIN users payer ON payer.id=w.owner_id
		   JOIN drawings d ON d.workspace_id=w.id
		   JOIN folders f ON f.id=d.folder_id AND f.workspace_id=w.id
		   WHERE `+teamMembership+` AND d.id=$3 AND d.user_id=w.owner_id AND d.deleted_at IS NULL
		    AND d.visibility='public' AND d.folder_visibility='public' AND f.visibility='public'
		    AND d.encryption_mode='rest' AND d.rest_cipher_format=$4
		    AND d.elements_encrypted IS NOT NULL AND d.rest_key_id IS NOT NULL`,
		actor, workspace, canvas, crypto.Format).Scan(&revision, &name, &tier, &status, &anonymous)
	if err != nil {
		return 0, "", translate(err)
	}
	if !domain.CanUsePersonalCloud(&auth.User{IsAnonymous: anonymous, SubscriptionTier: tier, SubscriptionStatus: status}) {
		return 0, "", application.ErrMissing
	}
	return revision, name, nil
}
