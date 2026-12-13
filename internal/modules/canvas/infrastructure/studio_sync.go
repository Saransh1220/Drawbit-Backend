package infrastructure

import (
	"bytes"
	"context"
	"errors"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/jackc/pgx/v5"
)

const studioGuestActive = ` FROM canvas_studio_rooms s JOIN canvas_studio_guests g ON g.room_id=s.id
	WHERE s.id=$1 AND g.credential_digest=$2 AND g.expires_at>statement_timestamp() AND ` + studioActive

func (r *Repository) WriteStudioCheckpoint(ctx context.Context, room string, manager domain.StudioManager, checkpoint domain.StudioCheckpoint) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var latest, current int
		err := tx.QueryRow(ctx, `SELECT sync_sequence,coalesce(checkpoint_sequence,0) FROM canvas_studio_rooms s
			WHERE s.id=$1 AND (s.host_id=nullif($2,'') OR (s.host_id IS NULL AND s.host_digest=$3))
			AND `+studioActive+` FOR UPDATE OF s`, room, manager.AccountID, manager.Digest).Scan(&latest, &current)
		if err != nil {
			return studioMissing(err)
		}
		if checkpoint.Through > latest {
			return api.NewConflict("Checkpoint is ahead of the room")
		}
		if checkpoint.Through <= current {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE canvas_studio_rooms SET checkpoint_sequence=$2,checkpoint_ciphertext=$3
			WHERE id=$1`, room, checkpoint.Through, checkpoint.Ciphertext)
		return err
	})
}

func (r *Repository) ReadStudioCheckpoint(ctx context.Context, room string, digest [32]byte) (checkpoint domain.StudioCheckpoint, err error) {
	err = r.pool.QueryRow(ctx, `SELECT coalesce(s.checkpoint_sequence,0),s.checkpoint_ciphertext`+studioGuestActive,
		room, digest[:]).Scan(&checkpoint.Through, &checkpoint.Ciphertext)
	return checkpoint, studioMissing(err)
}

func (r *Repository) AppendStudioUpdate(ctx context.Context, room string, digest [32]byte, id string, ciphertext []byte) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var next, used int
		// The room lock gives all accepted updates a durable, gap-free sequence.
		// Lock the admission as well so Leave and a write cannot pass each other.
		err := tx.QueryRow(ctx, `SELECT s.sync_sequence,s.sync_bytes`+studioGuestActive+` FOR UPDATE OF s FOR SHARE OF g`,
			room, digest[:]).Scan(&next, &used)
		if err != nil {
			return studioMissing(err)
		}
		var previous []byte
		err = tx.QueryRow(ctx, `SELECT ciphertext FROM canvas_studio_updates WHERE room_id=$1 AND update_id=$2`,
			room, id).Scan(&previous)
		if err == nil {
			if !bytes.Equal(previous, ciphertext) {
				return api.NewConflict("The update ID was already used")
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if next >= domain.StudioMaxUpdates || len(ciphertext) > domain.StudioMaxLogBytes-used {
			return api.NewTooManyRequests("The session has reached its edit storage limit")
		}
		if _, err = tx.Exec(ctx, `INSERT INTO canvas_studio_updates(room_id,sequence,update_id,ciphertext)
			VALUES ($1,$2,$3,$4)`, room, next+1, id, ciphertext); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE canvas_studio_rooms SET sync_sequence=$2,sync_bytes=$3 WHERE id=$1`,
			room, next+1, used+len(ciphertext))
		return err
	})
}

func (r *Repository) ReadStudioUpdates(ctx context.Context, room string, digest [32]byte, after int) (updates []domain.StudioUpdate, latest int, err error) {
	// The admission check and the log read use the same database snapshot.
	rows, err := r.pool.Query(ctx, `WITH admitted AS (SELECT s.id,s.sync_sequence`+studioGuestActive+`)
		SELECT a.sync_sequence,u.sequence,u.update_id::text,u.ciphertext
		FROM admitted a LEFT JOIN LATERAL (
			SELECT sequence,update_id,ciphertext FROM canvas_studio_updates
			WHERE room_id=a.id AND sequence>$3 ORDER BY sequence LIMIT 16
		) u ON true ORDER BY u.sequence`, room, digest[:], after)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		found = true
		var seq *int
		var id *string
		var ciphertext []byte
		if err := rows.Scan(&latest, &seq, &id, &ciphertext); err != nil {
			return nil, 0, err
		}
		if seq != nil {
			updates = append(updates, domain.StudioUpdate{Sequence: *seq, ID: *id, Ciphertext: ciphertext})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if !found {
		return nil, 0, api.NewNotFound("Live session")
	}
	return updates, latest, nil
}
