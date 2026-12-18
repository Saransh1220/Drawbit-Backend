package infrastructure

import (
	"context"

	"github.com/jackc/pgx/v5"
)

const ownedPrivateTeamCanvas = teamCanvas + ` AND d.id=$3 AND w.owner_id=$1 AND d.user_id=$1
 AND NOT (` + teamCanvasPublic + `)`

func (r *Repository) ListPrivateViewers(ctx context.Context, actor, workspace, canvas string) ([]string, error) {
	var viewers []string
	err := r.pool.QueryRow(ctx, `SELECT ARRAY(
	 SELECT v.user_id FROM canvas_private_viewers v
	 WHERE v.canvas_id=d.id AND v.workspace_id=w.id ORDER BY v.user_id)`+
		ownedPrivateTeamCanvas, actor, workspace, canvas).Scan(&viewers)
	return viewers, translate(err)
}

func (r *Repository) SetPrivateViewer(ctx context.Context, actor, workspace, canvas, member string, grant bool) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := (transaction{tx: tx}).LockOwnedWorkspace(ctx, actor, workspace); err != nil {
			return err
		}
		var id string
		err := tx.QueryRow(ctx, `SELECT d.id`+ownedPrivateTeamCanvas+` FOR UPDATE OF d`, actor, workspace, canvas).Scan(&id)
		if err != nil {
			return translate(err)
		}
		if !grant {
			_, err = tx.Exec(ctx, `DELETE FROM canvas_private_viewers
			 WHERE canvas_id=$1 AND workspace_id=$2 AND user_id=$3`, canvas, workspace, member)
			return err
		}
		err = tx.QueryRow(ctx, `SELECT m.user_id FROM workspace_members m
		 JOIN users u ON u.id=m.user_id AND NOT u.is_anonymous
		 WHERE m.workspace_id=$1 AND m.user_id=$2 AND m.status='active' AND m.role IN ('admin','member')
		 FOR SHARE OF m,u`, workspace, member).Scan(&id)
		if err != nil {
			return translate(err)
		}
		_, err = tx.Exec(ctx, `INSERT INTO canvas_private_viewers (canvas_id, workspace_id, user_id)
		 VALUES ($1,$2,$3) ON CONFLICT (canvas_id,user_id) DO NOTHING`, canvas, workspace, member)
		return err
	})
}
