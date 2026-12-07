package infrastructure

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	canvas "github.com/drawbit/backend/internal/modules/canvas/domain"
	"github.com/drawbit/backend/internal/modules/workspace/domain"
	"github.com/drawbit/backend/internal/shared/crypto"
	api "github.com/drawbit/backend/pkg/errors"
)

func (r Repository) FolderImpact(ctx context.Context, folder domain.Folder, owner string) (out domain.FolderImpact, err error) {
	rows, err := r.db.Query(ctx, `SELECT id,revision,deleted_at IS NOT NULL,
  coalesce(workspace_id=$2 AND user_id=$3 AND encryption_mode='rest' AND rest_cipher_format=$4
   AND rest_key_id IS NOT NULL AND elements_encrypted IS NOT NULL AND revision<$5,false)
  FROM drawings WHERE folder_id=$1 ORDER BY id FOR UPDATE`, folder.ID, folder.WorkspaceID, owner, crypto.Format, canvas.MaxRevision)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	hash := sha256.New()
	fmt.Fprintf(hash, "%q %q %q %d\n", folder.WorkspaceID, folder.ID, folder.Visibility, folder.UpdatedAt)
	for rows.Next() {
		var id string
		var revision int64
		var deleted, eligible bool
		if err := rows.Scan(&id, &revision, &deleted, &eligible); err != nil {
			return out, err
		}
		if deleted {
			out.TrashCount++
		} else {
			out.CanvasCount++
		}
		if !eligible {
			out.BlockedCount++
		}
		fmt.Fprintf(hash, "%q %d %t %t\n", id, revision, deleted, eligible)
	}
	out.Review = hex.EncodeToString(hash.Sum(nil))
	return out, rows.Err()
}

func (r Repository) ApplyFolderPlacement(ctx context.Context, source, destination domain.Folder, user *auth.User, expected int) error {
	// Trashed content keeps owner-only recovery even if its destination folder is shared.
	// Public restores cannot load a checkpoint from before the latest publication.
	cmd, err := r.db.Exec(ctx, `UPDATE drawings SET folder_id=$4,folder_visibility=$5::text,
  visibility=CASE WHEN deleted_at IS NULL THEN $5::text ELSE 'private' END,
  team_shared_since_revision=CASE WHEN deleted_at IS NULL AND $5::text='public'
   AND ($6<>'public' OR visibility<>'public' OR folder_visibility<>'public')
   THEN revision+1 ELSE team_shared_since_revision END,
  revision=revision+1,private_member_ids='[]'::jsonb,
  updated_at=greatest(clock_timestamp(),updated_at),updated_by=$3,updated_by_name=$7,updated_by_client_id=NULL,
  checkpoint_due_at=CASE WHEN deleted_at IS NULL THEN clock_timestamp() ELSE NULL END,
  last_mutation_id=NULL,last_mutation_kind=NULL,last_mutation_actor_id=NULL,last_mutation_mac=NULL,last_mutation_key_id=NULL
  WHERE folder_id=$1 AND workspace_id=$2 AND user_id=$3 AND encryption_mode='rest'
   AND rest_cipher_format=$8 AND revision<$9`, source.ID, source.WorkspaceID, user.ID, destination.ID,
		destination.Visibility, source.Visibility, user.DisplayName, crypto.Format, canvas.MaxRevision)
	if err == nil && cmd.RowsAffected() != int64(expected) {
		return api.NewConflict("The folder contents changed")
	}
	return err
}
