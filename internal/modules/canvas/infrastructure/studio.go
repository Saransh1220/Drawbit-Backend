package infrastructure

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"time"

	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	"github.com/drawbit/backend/internal/shared/crypto"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Recheck the live source at admission and resume. A draft is isolated from
// later scene revisions, but deleting the source or losing the right to host
// must stop further access to its room.
const studioSourceAvailable = `(s.host_id IS NULL OR EXISTS (
 SELECT 1 FROM drawings d
 JOIN users u ON u.id = d.user_id
 WHERE d.id = s.source_canvas_id AND d.user_id = s.host_id AND d.deleted_at IS NULL
  AND d.workspace_id IS NOT DISTINCT FROM s.workspace_id
  AND d.encryption_mode = 'rest' AND d.rest_cipher_format = '` + crypto.Format + `'
  AND NOT u.is_anonymous AND u.subscription_tier = 'Plus' AND u.subscription_status IN ('active','trialing')
  AND ((d.workspace_id IS NULL AND d.folder_id IS NULL AND d.visibility = 'private')
   OR EXISTS (SELECT 1 FROM workspaces w JOIN folders f ON f.workspace_id = w.id
       WHERE w.id = d.workspace_id AND w.owner_id = s.host_id AND f.id = d.folder_id))
))`

const studioActive = `s.ended_at IS NULL AND s.expires_at > statement_timestamp() AND ` + studioSourceAvailable

func studioMissing(err error) error {
	if errors.Is(err, application.ErrMissing) || errors.Is(err, pgx.ErrNoRows) {
		return api.NewNotFound("Live session")
	}
	return err
}

func (r *Repository) CreateStudio(ctx context.Context, cmd domain.StudioCreate) (room domain.StudioRoom, err error) {
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		// An exclusive host lock also serializes the per-host room quota.
		account, err := readAccount(ctx, tx, accountQuery+" FOR UPDATE", cmd.HostID)
		if err != nil {
			return studioMissing(err)
		}
		if !domain.CanUsePersonalCloud(account) {
			return api.NewNotFound("Canvas")
		}
		t := transaction{tx}
		var source domain.Drawing
		if cmd.Source.WorkspaceID == nil {
			source, err = t.LockDrawing(ctx, cmd.HostID, cmd.Source.CanvasID)
		} else {
			workspace := *cmd.Source.WorkspaceID
			if err = t.LockOwnedWorkspace(ctx, cmd.HostID, workspace); err == nil {
				source, err = t.LockTeamDrawing(ctx, cmd.HostID, workspace, cmd.Source.CanvasID)
			}
		}
		if err != nil {
			return studioMissing(err)
		}
		var (
			existingDigest, existingCiphertext []byte
			existingCanvas                     string
			existingRevision                   int64
			existingNotes                      bool
		)
		err = tx.QueryRow(ctx, `SELECT s.id::text,s.link_generation,s.expires_at,s.source_canvas_id,
			s.source_revision,s.includes_notes,s.link_digest,s.sealed_snapshot
			FROM canvas_studio_rooms s WHERE s.id=$1 AND s.host_id=$2 AND `+studioActive,
			cmd.ID, cmd.HostID).Scan(&room.ID, &room.LinkGeneration, &room.ExpiresAt,
			&existingCanvas, &existingRevision, &existingNotes, &existingDigest, &existingCiphertext)
		if err == nil {
			if existingCanvas != cmd.Source.CanvasID || existingRevision != cmd.Source.Revision ||
				existingNotes != cmd.IncludesNotes || !bytes.Equal(existingDigest, cmd.LinkDigest[:]) ||
				!bytes.Equal(existingCiphertext, cmd.Ciphertext) {
				return api.NewConflict("Room creation was already used")
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if source.Revision != cmd.Source.Revision {
			return api.NewConflict("The source canvas changed. Reopen it before starting a session.")
		}
		var active int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM canvas_studio_rooms
			WHERE host_id=$1 AND ended_at IS NULL AND expires_at > statement_timestamp()`, cmd.HostID).Scan(&active); err != nil {
			return err
		}
		if active >= domain.StudioRoomsPerHost {
			return api.NewTooManyRequests("End an existing live session before starting another")
		}
		err = tx.QueryRow(ctx, `INSERT INTO canvas_studio_rooms
			(id,source_canvas_id,workspace_id,host_id,source_revision,includes_notes,sealed_snapshot,link_digest)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT (id) DO NOTHING
			RETURNING id::text,link_generation,expires_at`,
			cmd.ID, cmd.Source.CanvasID, cmd.Source.WorkspaceID, cmd.HostID, cmd.Source.Revision, cmd.IncludesNotes,
			cmd.Ciphertext, cmd.LinkDigest[:]).Scan(&room.ID, &room.LinkGeneration, &room.ExpiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return api.NewConflict("Room ID is unavailable")
		}
		return err
	})
	return room, err
}

func (r *Repository) RotateStudioLink(ctx context.Context, manager domain.StudioManager, room string, generation int, digest [32]byte) (result domain.StudioRoom, err error) {
	err = r.pool.QueryRow(ctx, `UPDATE canvas_studio_rooms s
		SET link_digest=$4, link_generation=CASE WHEN link_digest=$4 THEN link_generation ELSE link_generation+1 END
		WHERE s.id=$2 AND (s.host_id=nullif($1,'') OR (s.host_id IS NULL AND s.host_digest=$5)) AND `+studioActive+`
		  AND (s.link_generation=$3 OR (s.link_generation=$3+1 AND s.link_digest=$4))
		RETURNING id::text,link_generation,expires_at`, manager.AccountID, room, generation, digest[:], manager.Digest).
		Scan(&result.ID, &result.LinkGeneration, &result.ExpiresAt)
	return result, studioMissing(err)
}

func (r *Repository) EndStudio(ctx context.Context, manager domain.StudioManager, room string) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var ended string
		err := tx.QueryRow(ctx, `UPDATE canvas_studio_rooms
			SET ended_at=coalesce(ended_at,statement_timestamp()),sealed_snapshot=NULL,link_digest=NULL,
				sync_sequence=0,sync_bytes=0,checkpoint_sequence=NULL,checkpoint_ciphertext=NULL,
				sync_floor=0,recovery_ciphertext=NULL
			WHERE id=$2 AND (host_id=nullif($1,'') OR (host_id IS NULL AND host_digest=$3)) RETURNING id::text`, manager.AccountID, room, manager.Digest).Scan(&ended)
		if err != nil {
			return studioMissing(err)
		}
		if _, err = tx.Exec(ctx, `DELETE FROM canvas_studio_updates WHERE room_id=$1`, room); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `DELETE FROM canvas_studio_update_receipts WHERE room_id=$1`, room); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `DELETE FROM canvas_studio_assets WHERE room_id=$1`, room); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM canvas_studio_guests WHERE room_id=$1`, room)
		return err
	})
}

func (r *Repository) JoinStudio(ctx context.Context, cmd domain.StudioJoin) (view domain.StudioGuestView, err error) {
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var ciphertext []byte
		var valid bool
		// Check the link in SQL before taking the lock. Rotate/end and quota
		// changes serialize on the same room row.
		err := tx.QueryRow(ctx, `SELECT s.sealed_snapshot,s.includes_notes,s.sync_floor FROM canvas_studio_rooms s
			WHERE s.id=$1 AND s.link_digest=$2 AND `+studioActive+` FOR UPDATE OF s`,
			cmd.RoomID, cmd.LinkDigest[:]).Scan(&ciphertext, &view.IncludesNotes, &view.ReplayFloor)
		if err != nil {
			return studioMissing(err)
		}
		// The room lock may have been acquired after the query started.
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM canvas_studio_rooms s WHERE s.id=$1 AND s.link_digest=$2 AND `+studioActive+`)`,
			cmd.RoomID, cmd.LinkDigest[:]).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return api.NewNotFound("Live session")
		}
		if view.ReplayFloor > 0 && !cmd.ReplayRequested {
			return api.NewBadRequest("Update Drawbit to open this Studio room.")
		}
		if _, err = tx.Exec(ctx, `DELETE FROM canvas_studio_guests WHERE room_id=$1 AND expires_at <= statement_timestamp()`, cmd.RoomID); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT id::text,display_name,expires_at,coalesce(presence_id,id)::text FROM canvas_studio_guests
			WHERE room_id=$1 AND credential_digest=$2`, cmd.RoomID, cmd.CredentialDigest[:]).
			Scan(&view.Guest.ID, &view.Guest.Name, &view.Guest.ExpiresAt, &view.Guest.PresenceID)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `INSERT INTO canvas_studio_guests (room_id,id,display_name,credential_digest,expires_at,presence_id)
				SELECT $1,$2,$3,$4,least(expires_at, statement_timestamp()+interval '15 minutes'),nullif($6,'')::uuid
				FROM canvas_studio_rooms s WHERE s.id=$1 AND
				(SELECT count(*) FROM canvas_studio_guests g WHERE g.room_id=s.id) < $5
				RETURNING id::text,display_name,expires_at,coalesce(presence_id,id)::text`, cmd.RoomID, uuid.NewString(), cmd.Name,
				cmd.CredentialDigest[:], domain.StudioGuestsPerRoom, cmd.PresenceID).
				Scan(&view.Guest.ID, &view.Guest.Name, &view.Guest.ExpiresAt, &view.Guest.PresenceID)
			if errors.Is(err, pgx.ErrNoRows) {
				return api.NewTooManyRequests("This live session is full")
			}
		}
		if err != nil {
			return err
		}
		view.RoomID = cmd.RoomID
		view.SealedSnapshot = base64.RawURLEncoding.EncodeToString(ciphertext)
		return nil
	})
	return view, err
}

func (r *Repository) ResumeStudio(ctx context.Context, room string, digest [32]byte, snapshot bool) (view domain.StudioGuestView, err error) {
	var ciphertext []byte
	err = r.pool.QueryRow(ctx, `SELECT s.id::text,g.id::text,g.display_name,g.expires_at,s.includes_notes,CASE WHEN $3 THEN s.sealed_snapshot END,
		coalesce(g.presence_id,g.id)::text,s.sync_floor
		FROM canvas_studio_rooms s JOIN canvas_studio_guests g ON g.room_id=s.id
		WHERE s.id=$1 AND g.credential_digest=$2 AND g.expires_at > statement_timestamp()
		  AND `+studioActive, room, digest[:], snapshot).Scan(&view.RoomID, &view.Guest.ID, &view.Guest.Name,
		&view.Guest.ExpiresAt, &view.IncludesNotes, &ciphertext, &view.Guest.PresenceID, &view.ReplayFloor)
	if err != nil {
		return view, studioMissing(err)
	}
	view.SealedSnapshot = base64.RawURLEncoding.EncodeToString(ciphertext)
	return view, nil
}

func (r *Repository) RenewStudioAdmission(ctx context.Context, room string, digest [32]byte) (expires time.Time, err error) {
	// Take the room lock before touching the grant, in the same order as ending
	// a room or appending an update. Recheck both expiries after waiting for it.
	err = r.pool.QueryRow(ctx, `WITH active_room AS MATERIALIZED (
		SELECT s.id,s.expires_at FROM canvas_studio_rooms s WHERE s.id=$1 AND `+studioActive+`
		FOR SHARE OF s
	)
	UPDATE canvas_studio_guests g
	SET expires_at=least(s.expires_at, clock_timestamp()+interval '15 minutes')
	FROM active_room s
	WHERE g.room_id=s.id AND g.credential_digest=$2 AND
		g.expires_at>clock_timestamp() AND s.expires_at>clock_timestamp()
	RETURNING g.expires_at`, room, digest[:]).Scan(&expires)
	return expires, studioMissing(err)
}

func (r *Repository) LeaveStudio(ctx context.Context, room string, digest [32]byte) error {
	_, err := r.pool.Exec(ctx, `DELETE FROM canvas_studio_guests WHERE room_id=$1 AND credential_digest=$2`, room, digest[:])
	return err
}

func (r *Repository) CleanupExpiredStudio(ctx context.Context) error {
	_, err := r.pool.Exec(ctx, `DELETE FROM canvas_studio_rooms WHERE id IN (
		SELECT id FROM canvas_studio_rooms WHERE expires_at <= statement_timestamp()
		ORDER BY expires_at,id LIMIT 100 FOR UPDATE SKIP LOCKED
	)`)
	return err
}

func (r *Repository) StudioGuests(ctx context.Context, manager domain.StudioManager, room string) ([]domain.StudioGuest, error) {
	rows, err := r.pool.Query(ctx, `SELECT g.id::text,g.display_name,g.expires_at
		FROM canvas_studio_rooms s LEFT JOIN canvas_studio_guests g
		ON g.room_id=s.id AND g.expires_at>statement_timestamp()
		WHERE s.id=$1 AND (s.host_id=nullif($2,'') OR (s.host_id IS NULL AND s.host_digest=$3)) AND `+studioActive+` ORDER BY g.expires_at,g.id`, room, manager.AccountID, manager.Digest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	guests := []domain.StudioGuest{}
	found := false
	for rows.Next() {
		found = true
		var id *string
		var name *string
		var expiry *time.Time
		if err := rows.Scan(&id, &name, &expiry); err != nil {
			return nil, err
		}
		if id != nil {
			guests = append(guests, domain.StudioGuest{ID: *id, Name: *name, ExpiresAt: *expiry})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !found {
		return nil, api.NewNotFound("Live session")
	}
	return guests, nil
}

func (r *Repository) CreateStudioDraft(ctx context.Context, cmd domain.StudioCreate) (room domain.StudioRoom, err error) {
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		// Serialize the bounded allocation of anonymous room storage.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(447210713)`); err != nil {
			return err
		}
		var cipher, link []byte
		var includesNotes bool
		err := tx.QueryRow(ctx, `SELECT s.id::text,s.link_generation,s.expires_at,s.sealed_snapshot,s.link_digest,s.includes_notes
			FROM canvas_studio_rooms s WHERE s.id=$1 AND s.host_id IS NULL AND s.host_digest=$2 AND `+studioActive,
			cmd.ID, cmd.HostDigest).Scan(&room.ID, &room.LinkGeneration, &room.ExpiresAt, &cipher, &link, &includesNotes)
		if err == nil {
			if includesNotes != cmd.IncludesNotes || !bytes.Equal(cipher, cmd.Ciphertext) || !bytes.Equal(link, cmd.LinkDigest[:]) {
				return api.NewConflict("Room creation was already used")
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var count int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM canvas_studio_rooms
			WHERE host_id IS NULL AND ended_at IS NULL AND expires_at>statement_timestamp()`).Scan(&count); err != nil {
			return err
		}
		if count >= 100 {
			return api.NewTooManyRequests("Draft room capacity is currently full")
		}
		err = tx.QueryRow(ctx, `INSERT INTO canvas_studio_rooms (id,host_digest,includes_notes,sealed_snapshot,link_digest)
			VALUES ($1,$2,$3,$4,$5) ON CONFLICT(id) DO NOTHING RETURNING id::text,link_generation,expires_at`,
			cmd.ID, cmd.HostDigest, cmd.IncludesNotes, cmd.Ciphertext, cmd.LinkDigest[:]).Scan(&room.ID, &room.LinkGeneration, &room.ExpiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return api.NewConflict("Room ID is unavailable")
		}
		return err
	})
	return room, err
}

func (r *Repository) StudioAccountName(ctx context.Context, account string) (string, error) {
	user, err := r.ReadCanvasAccount(ctx, account)
	if err != nil {
		return "", studioMissing(err)
	}
	if user.IsAnonymous {
		return "", api.NewUnauthorized("Use a guest display name")
	}
	if user.DisplayName != nil {
		if name, ok := domain.StudioDisplayName(*user.DisplayName); ok {
			return name, nil
		}
	}
	return "Drawbit member", nil
}
func (t transaction) LockStudioResult(ctx context.Context, room, actor, canvas string, workspace *string, revision int64) (bool, error) {
	var includesNotes bool
	err := t.tx.QueryRow(ctx, `SELECT s.includes_notes FROM canvas_studio_rooms s
		WHERE s.id=$1 AND s.host_id=$2 AND s.source_canvas_id=$3 AND s.workspace_id IS NOT DISTINCT FROM $4::varchar
		AND s.source_revision=$5 AND s.ended_at IS NULL AND s.expires_at > statement_timestamp()
		FOR UPDATE OF s`, room, actor, canvas, workspace, revision).Scan(&includesNotes)
	return includesNotes, studioMissing(err)
}
