package infrastructure

import (
	"context"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	"github.com/drawbit/backend/internal/shared/crypto"
	"github.com/google/uuid"
)

func (t transaction) RecordTeamCanvasActivity(ctx context.Context, canvas domain.TeamMetadata, actor, event string) error {
	name := "Workspace member"
	if canvas.EditorName != nil && *canvas.EditorName != "" {
		name = *canvas.EditorName
	}
	shared := canvas.Visibility == "public"
	// The canvas row remains locked by the write transaction while checking the last recorded edit.
	_, err := t.tx.Exec(ctx, `INSERT INTO workspace_activities
	 (id,workspace_id,type,actor_id,actor_name,target_id,target_name,target_type,drawing_id,team_visible,created_at)
	 SELECT $1,$2::varchar,$3::varchar,$4::varchar,$5,$6::varchar,$7,'canvas',$6::varchar,$8::boolean,statement_timestamp()
	 WHERE $3<>'canvas_updated' OR NOT EXISTS (
	  SELECT 1 FROM workspace_activities WHERE workspace_id=$2 AND drawing_id=$6
	    AND target_type='canvas' AND type='canvas_updated' AND actor_id=$4 AND team_visible=$8
	    AND created_at > statement_timestamp() - interval '1 minute'
	 )`, uuid.NewString(), canvas.WorkspaceID, event, actor, name, canvas.ID, canvas.Title, shared)
	return err
}

func (t transaction) LockOwnedWorkspace(ctx context.Context, actor, workspace string) error {
	var id string
	return translate(t.tx.QueryRow(ctx, `SELECT id FROM workspaces WHERE id=$1 AND owner_id=$2 FOR UPDATE`,
		workspace, actor).Scan(&id))
}

func (t transaction) TeamWorkspaceOwner(ctx context.Context, actor, workspace string) (string, error) {
	var owner string
	err := t.tx.QueryRow(ctx, `SELECT w.owner_id`+teamWorkspace+` WHERE `+teamMembership, actor, workspace).Scan(&owner)
	return owner, translate(err)
}

func (t transaction) TeamEditorName(ctx context.Context, actor, workspace string) (*string, error) {
	var name *string
	err := t.tx.QueryRow(ctx, `SELECT actor.display_name`+teamWorkspace+` WHERE `+teamMembership, actor, workspace).Scan(&name)
	return name, translate(err)
}

func (t transaction) LockTeamFolder(ctx context.Context, workspace, folder string) (string, error) {
	var value string
	err := t.tx.QueryRow(ctx, `SELECT visibility FROM folders WHERE workspace_id=$1 AND id=$2 FOR UPDATE`,
		workspace, folder).Scan(&value)
	return value, translate(err)
}

const teamLifecycleScope = `user_id=$1 AND id=$2 AND workspace_id=$3
 AND encryption_mode='rest' AND rest_cipher_format='` + crypto.Format + `'
 AND EXISTS (SELECT 1 FROM folders f WHERE f.id=drawings.folder_id AND f.workspace_id=drawings.workspace_id)`

const teamWriteScope = teamLifecycleScope + " AND deleted_at IS NULL"

func (t transaction) LockTeamLifecycleDrawing(ctx context.Context, actor, workspace, canvas string) (domain.Drawing, error) {
	return readDrawing(t.tx.QueryRow(ctx, `SELECT `+encrypted+` FROM drawings WHERE `+teamLifecycleScope+
		` FOR UPDATE`, actor, canvas, workspace))
}

func (t transaction) DeleteTeamDrawing(ctx context.Context, d domain.Drawing, prior int64) (domain.Drawing, error) {
	return readDrawing(t.tx.QueryRow(ctx, `UPDATE drawings SET revision=$5,
	 updated_at=greatest(statement_timestamp(),updated_at),updated_by=$1,updated_by_name=$6,
	 deleted_at=statement_timestamp(),deleted_by=$1,checkpoint_due_at=NULL,
	 last_mutation_id=$7,last_mutation_kind='delete',last_mutation_actor_id=$1,
	 last_mutation_mac=$8,last_mutation_key_id=$9 WHERE `+teamWriteScope+` AND revision=$4 RETURNING `+encrypted,
		d.OwnerID, d.ID, d.WorkspaceID, prior, d.Revision, d.EditorName,
		d.Receipt.ID, d.Receipt.MAC, d.Receipt.KeyID))
}

func (t transaction) LockTeamDrawing(ctx context.Context, actor, workspace, canvas string) (domain.Drawing, error) {
	return readDrawing(t.tx.QueryRow(ctx, `SELECT `+encrypted+` FROM drawings WHERE `+teamWriteScope+
		` FOR UPDATE`, actor, canvas, workspace))
}

func (t transaction) LockDueTeamDrawing(ctx context.Context, actor, workspace, canvas string) (domain.Drawing, error) {
	return readDrawing(t.tx.QueryRow(ctx, `SELECT `+encrypted+` FROM drawings WHERE `+teamWriteScope+
		` AND checkpoint_due_at <= statement_timestamp() FOR UPDATE SKIP LOCKED`, actor, canvas, workspace))
}

func (t transaction) SaveTeamDrawing(ctx context.Context, d domain.Drawing, prior int64, client string) (m domain.Metadata, err error) {
	err = t.tx.QueryRow(ctx, `UPDATE drawings SET revision=$5,payload_revision=$5,
	 updated_at=greatest(clock_timestamp(),updated_at),updated_by=$12,updated_by_name=$6,
	 updated_by_client_id=nullif($7,''),elements_encrypted=$8,rest_key_id=$9,
	 last_mutation_id=$10,last_mutation_kind='save',last_mutation_actor_id=$12,
	 last_mutation_mac=$11,last_mutation_key_id=$9
	 WHERE `+teamWriteScope+` AND revision=$4 RETURNING `+metadata,
		d.OwnerID, d.ID, d.WorkspaceID, prior, d.Revision, d.EditorName, client,
		d.Ciphertext, d.KeyID, d.Receipt.ID, d.Receipt.MAC, d.Receipt.ActorID).Scan(metadataFields(&m)...)
	return m, translate(err)
}

func (t transaction) MoveTeamDrawing(ctx context.Context, d domain.Drawing, prior int64, sourceFolder string) (domain.Drawing, error) {
	return readDrawing(t.tx.QueryRow(ctx, `UPDATE drawings SET folder_id=$5, visibility=$6, folder_visibility=$6,
  private_member_ids='[]'::jsonb, revision=$7,team_shared_since_revision=$8,
  updated_at=greatest(clock_timestamp(),updated_at), updated_by=$1, updated_by_name=$9, updated_by_client_id=NULL,
  last_mutation_id=$10,last_mutation_kind='move',last_mutation_actor_id=$1,last_mutation_mac=$11,last_mutation_key_id=$12
  WHERE `+teamWriteScope+` AND revision=$4 AND folder_id=$13 RETURNING `+encrypted,
		d.OwnerID, d.ID, d.WorkspaceID, prior, d.FolderID, d.Visibility, d.Revision, d.TeamSharedSinceRevision,
		d.EditorName, d.Receipt.ID, d.Receipt.MAC, d.Receipt.KeyID, sourceFolder))
}
