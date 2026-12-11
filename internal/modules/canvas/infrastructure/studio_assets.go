package infrastructure

import (
	"context"
	"errors"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/jackc/pgx/v5"
)

func (r *Repository) PutStudioAsset(ctx context.Context, manager domain.StudioManager, room, fileID string, guest []byte, data []byte) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(ctx, `SELECT s.id::text FROM canvas_studio_rooms s
			WHERE s.id=$1 AND (
			    s.host_id=nullif($2,'') OR (s.host_id IS NULL AND s.host_digest=$3)
			    OR EXISTS (SELECT 1 FROM canvas_studio_guests g WHERE g.room_id=s.id
			               AND g.credential_digest=$4 AND g.expires_at > statement_timestamp())
			)
			AND `+studioActive+` FOR UPDATE OF s`, room, manager.AccountID, manager.Digest, guest).Scan(&id)
		if err != nil {
			return studioMissing(err)
		}
		var count, size int
		var exists bool
		err = tx.QueryRow(ctx, `SELECT count(*), coalesce(sum(octet_length(ciphertext)),0), coalesce(bool_or(file_id=$2), false)
			FROM canvas_studio_assets WHERE room_id=$1`, room, fileID).Scan(&count, &size, &exists)
		if err != nil || exists {
			return err
		}
		if count >= domain.MaxAssetsPerCanvas || size+len(data) > 24<<20 {
			return api.NewBadRequest("This session reached its image storage limit")
		}
		_, err = tx.Exec(ctx, "INSERT INTO canvas_studio_assets (room_id,file_id,ciphertext) VALUES ($1,$2,$3)", room, fileID, data)
		return err
	})
}

func (r *Repository) ReadStudioAsset(ctx context.Context, room string, guest [32]byte, fileID string) ([]byte, error) {
	var data []byte
	err := r.pool.QueryRow(ctx, `SELECT a.ciphertext FROM canvas_studio_rooms s
		JOIN canvas_studio_guests g ON g.room_id=s.id
		JOIN canvas_studio_assets a ON a.room_id=s.id AND a.file_id=$3
		WHERE s.id=$1 AND g.credential_digest=$2 AND g.expires_at > statement_timestamp()
		AND `+studioActive, room, guest[:], fileID).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, api.NewNotFound("Session image")
	}
	return data, err
}
