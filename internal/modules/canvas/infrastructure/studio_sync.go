package infrastructure

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/jackc/pgx/v5"
)

const studioGuestActive = ` FROM canvas_studio_rooms s JOIN canvas_studio_guests g ON g.room_id=s.id
	WHERE s.id=$1 AND g.credential_digest=$2 AND g.expires_at>statement_timestamp() AND ` + studioActive

func (r *Repository) SetStudioReplayCapability(ctx context.Context, room string, digest [32]byte, capable bool, after int) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var floor int
		var previous *bool
		if err := tx.QueryRow(ctx, `SELECT s.sync_floor,g.replay_ready`+studioGuestActive+` FOR SHARE OF s FOR UPDATE OF g`,
			room, digest[:]).Scan(&floor, &previous); err != nil {
			return studioMissing(err)
		}
		if !capable && after < floor {
			return domain.ErrStudioReplayUpgrade
		}
		// A grant may have connections on multiple Go processes. Once a
		// legacy socket has used it, a newer socket cannot make it safe to prune.
		if previous != nil && (!*previous || capable == *previous) {
			return nil
		}
		_, err := tx.Exec(ctx, `UPDATE canvas_studio_guests SET replay_ready=$3 WHERE room_id=$1 AND credential_digest=$2`,
			room, digest[:], capable)
		return err
	})
}

func (r *Repository) WriteStudioCheckpoint(ctx context.Context, room string, manager domain.StudioManager, checkpoint domain.StudioCheckpoint) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var latest, current, floor int
		var previous []byte
		err := tx.QueryRow(ctx, `SELECT sync_sequence,coalesce(checkpoint_sequence,0),sync_floor,checkpoint_ciphertext
			FROM canvas_studio_rooms s
			WHERE s.id=$1 AND (s.host_id=nullif($2,'') OR (s.host_id IS NULL AND s.host_digest=$3))
			AND `+studioActive+` FOR UPDATE OF s`, room, manager.AccountID, manager.Digest).
			Scan(&latest, &current, &floor, &previous)
		if err != nil {
			return studioMissing(err)
		}
		if checkpoint.Through > latest {
			return api.NewConflict("Checkpoint is ahead of the room")
		}
		if checkpoint.Through <= current {
			return nil
		}
		digest := sha256.Sum256(previous)
		prune := current > floor && current == checkpoint.Base && bytes.Equal(checkpoint.BaseDigest, digest[:])
		if prune {
			// Read after acquiring the room lock so an admission committed while
			// this writer was waiting is visible before any history is removed.
			var legacy bool
			err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM canvas_studio_guests
				WHERE room_id=$1 AND replay_ready IS DISTINCT FROM true AND expires_at>statement_timestamp())`, room).Scan(&legacy)
			if err != nil {
				return err
			}
			prune = !legacy
		}
		if prune {
			var freed int
			err = tx.QueryRow(ctx, `WITH removed AS (
				DELETE FROM canvas_studio_updates WHERE room_id=$1 AND sequence<=$2
				RETURNING update_id,ciphertext
			), saved_receipts AS (
				INSERT INTO canvas_studio_update_receipts(room_id,update_id,ciphertext_hash)
				SELECT $1,update_id,sha256(ciphertext) FROM removed
			)
			SELECT coalesce(sum(octet_length(ciphertext)),0) FROM removed`, room, current).Scan(&freed)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE canvas_studio_rooms
				SET checkpoint_sequence=$2,checkpoint_ciphertext=$3,sync_floor=$4,
				recovery_ciphertext=$5,sync_bytes=sync_bytes-$6 WHERE id=$1`,
				room, checkpoint.Through, checkpoint.Ciphertext, current, previous, freed)
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE canvas_studio_rooms SET checkpoint_sequence=$2,checkpoint_ciphertext=$3
			WHERE id=$1`, room, checkpoint.Through, checkpoint.Ciphertext)
		return err
	})
}

func (r *Repository) ReadStudioCheckpoint(ctx context.Context, room string, digest [32]byte, recovery bool) (checkpoint domain.StudioCheckpoint, err error) {
	err = r.pool.QueryRow(ctx, `SELECT CASE WHEN $3 THEN s.sync_floor ELSE coalesce(s.checkpoint_sequence,0) END,
		CASE WHEN $3 THEN s.recovery_ciphertext ELSE s.checkpoint_ciphertext END`+studioGuestActive,
		room, digest[:], recovery).Scan(&checkpoint.Through, &checkpoint.Ciphertext)
	return checkpoint, studioMissing(err)
}

func (r *Repository) AppendStudioUpdate(ctx context.Context, room string, digest [32]byte, id string, ciphertext []byte) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var next, used, floor int
		// The room lock gives all accepted updates a durable, gap-free sequence.
		// Lock the admission as well so Leave and a write cannot pass each other.
		err := tx.QueryRow(ctx, `SELECT s.sync_sequence,s.sync_bytes,s.sync_floor`+studioGuestActive+` FOR UPDATE OF s FOR SHARE OF g`,
			room, digest[:]).Scan(&next, &used, &floor)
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
		if floor > 0 {
			err = tx.QueryRow(ctx, `SELECT ciphertext_hash FROM canvas_studio_update_receipts
				WHERE room_id=$1 AND update_id=$2`, room, id).Scan(&previous)
			if err == nil {
				digest := sha256.Sum256(ciphertext)
				if !bytes.Equal(previous, digest[:]) {
					return api.NewConflict("The update ID was already used")
				}
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if next >= domain.StudioMaxSequence || next-floor >= domain.StudioMaxUpdates || len(ciphertext) > domain.StudioMaxLogBytes-used {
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
	rows, err := r.pool.Query(ctx, `WITH admitted AS (SELECT s.id,s.sync_sequence,s.sync_floor`+studioGuestActive+`)
		SELECT a.sync_sequence,a.sync_floor,u.sequence,u.update_id::text,u.ciphertext
		FROM admitted a LEFT JOIN LATERAL (
			SELECT sequence,update_id,ciphertext FROM canvas_studio_updates
			WHERE room_id=a.id AND a.sync_floor<=$3 AND sequence>$3 ORDER BY sequence LIMIT 16
		) u ON true ORDER BY u.sequence`, room, digest[:], after)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		found = true
		var seq *int
		var floor int
		var id *string
		var ciphertext []byte
		if err := rows.Scan(&latest, &floor, &seq, &id, &ciphertext); err != nil {
			return nil, 0, err
		}
		if after < floor {
			return nil, latest, domain.ErrStudioReplayPosition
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
