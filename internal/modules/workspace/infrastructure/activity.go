package infrastructure

import (
	"context"

	"github.com/drawbit/backend/internal/modules/workspace/domain"
	"github.com/drawbit/backend/internal/shared/crypto"
	"github.com/jackc/pgx/v5"
)

func (r Repository) Activities(ctx context.Context, actor, id string, after domain.ActivityPosition, limit int) ([]domain.Activity, error) {
	rows, err := r.db.Query(ctx, `SELECT a.id,a.workspace_id,a.type,a.actor_id,a.actor_name,
	 a.target_id,a.target_name,a.target_type,a.drawing_id,a.created_at
	 FROM workspaces w JOIN workspace_activities a ON a.workspace_id=w.id `+membership+`
	 WHERE w.id=$2 AND `+visible+`
	 AND (w.owner_id=$1 OR (a.team_visible AND (
	   a.target_type IN ('workspace','member')
	   OR (a.target_type='folder' AND (a.type='folder_deleted' OR EXISTS (
	     SELECT 1 FROM folders f WHERE f.id=a.target_id AND f.workspace_id=w.id AND f.visibility='public'
	   )))
	   OR (a.target_type='canvas' AND a.type IN ('canvas_created','canvas_updated','canvas_deleted','canvas_restored','canvas_renamed','canvas_moved')
	     AND a.drawing_id=a.target_id AND EXISTS (
	       SELECT 1 FROM drawings d
	       JOIN folders f ON f.id=d.folder_id AND f.workspace_id=d.workspace_id
	       WHERE d.id=a.drawing_id AND d.workspace_id=w.id AND f.visibility='public'
	         AND d.visibility='public' AND d.folder_visibility='public'
	         AND d.encryption_mode='rest' AND d.rest_cipher_format='`+crypto.Format+`'
	     ))
	 )))
	 AND ($3::timestamptz IS NULL OR (a.created_at,a.id)<($3,$4))
	 ORDER BY a.created_at DESC,a.id DESC LIMIT $5`, actor, id, after.Time, after.ID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (item domain.Activity, err error) {
		err = row.Scan(&item.ID, &item.WorkspaceID, &item.Type, &item.ActorID, &item.ActorName,
			&item.TargetID, &item.TargetName, &item.TargetType, &item.DrawingID, &item.Position.Time)
		if err == nil {
			item.CreatedAt = item.Position.Time.UnixMilli()
			item.Position.ID = item.ID
		}
		return item, err
	})
}
