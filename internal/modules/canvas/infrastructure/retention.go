package infrastructure

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/drawbit/backend/internal/shared/crypto"
	"github.com/jackc/pgx/v5"
)

type RetentionScope string

const (
	RetainHistory RetentionScope = "history"
	RetainTrash   RetentionScope = "trash"

	automaticCheckpointDays = 90
	maxAutomaticCheckpoints = 100
	trashDays               = 30
	retentionBatchSize      = 100
)

var ErrRetentionPreviewChanged = errors.New("retention preview changed; run a new preview")

type RetentionReport struct {
	Scope        RetentionScope `json:"scope"`
	Candidates   int            `json:"candidates"`
	More         bool           `json:"more"`
	Confirmation string         `json:"confirmation,omitempty"`
	Deleted      int64          `json:"deleted"`
}

type retentionCandidate struct {
	ID, CanvasID string
	Revision     int64
	AgeFrom      time.Time
}

const retentionCanvasScope = `d.encryption_mode = 'rest' AND d.rest_cipher_format = $1
 AND (
  (d.workspace_id IS NULL AND d.folder_id IS NULL AND d.visibility = 'private')
  OR EXISTS (
   SELECT 1 FROM folders f JOIN workspaces w ON w.id = f.workspace_id
   WHERE f.id = d.folder_id AND w.id = d.workspace_id AND w.owner_id = d.user_id
  )
 )`

const historyRetentionCandidates = `WITH ranked AS (
 SELECT v.id, v.drawing_id, d.revision, v.created_at,
  row_number() OVER (
   PARTITION BY v.drawing_id ORDER BY v.created_at DESC, v.source_revision DESC, v.id DESC
  ) AS position
 FROM drawing_versions v JOIN drawings d ON d.id = v.drawing_id
 WHERE ` + retentionCanvasScope + ` AND d.deleted_at IS NULL
  AND v.reason = 'autosave' AND v.payload_mode = 'rest' AND v.rest_cipher_format = $1
  AND v.source_revision IS NOT NULL
  AND v.workspace_id IS NOT DISTINCT FROM d.workspace_id
)
SELECT id, drawing_id, revision, created_at FROM ranked
WHERE position > 1 AND (position > $4 OR created_at < $2)
ORDER BY created_at, id LIMIT $3`

// The drawing FK cascades to versions and standalone legacy notes. Exclude both
// protected versions and data whose format or scope this policy does not cover.
const trashRetentionCandidates = `SELECT d.id, d.id, d.revision, d.deleted_at
FROM drawings d WHERE ` + retentionCanvasScope + ` AND d.deleted_at < $2
 AND NOT EXISTS (SELECT 1 FROM drawing_notes n WHERE n.drawing_id = d.id)
 AND NOT EXISTS (
  SELECT 1 FROM drawing_versions v WHERE v.drawing_id = d.id AND (
   v.reason NOT IN ('create', 'autosave', 'rename', 'delete', 'before_restore', 'restore', 'move')
   OR v.payload_mode <> 'rest' OR v.rest_cipher_format IS DISTINCT FROM $1
   OR v.source_revision IS NULL OR v.workspace_id IS DISTINCT FROM d.workspace_id
  )
 )
ORDER BY d.deleted_at, d.id LIMIT $3`

// RunRetention previews one batch when confirmation is empty. Apply locks the
// parent drawings like the canvas writers do, then rechecks the reviewed batch.
func (r *Repository) RunRetention(ctx context.Context, scope RetentionScope, confirmation string) (RetentionReport, error) {
	var report RetentionReport
	if scope != RetainHistory && scope != RetainTrash {
		return report, errors.New("invalid retention scope")
	}
	options := pgx.TxOptions{AccessMode: pgx.ReadOnly}
	if confirmation != "" {
		options.AccessMode = pgx.ReadWrite
	}
	err := pgx.BeginTxFunc(ctx, r.pool, options, func(tx pgx.Tx) error {
		var target, schema, serverStart string
		var now time.Time
		err := tx.QueryRow(ctx, `SELECT current_database(), current_schema(),
			pg_postmaster_start_time()::text, transaction_timestamp()`).Scan(&target, &schema, &serverStart, &now)
		if err != nil {
			return err
		}
		target += "/" + schema + "/" + serverStart
		candidates, err := retentionCandidates(ctx, tx, scope, now.UTC())
		if err != nil {
			return err
		}
		report, candidates = previewRetention(scope, target, candidates)
		if confirmation == "" {
			return nil
		}
		if confirmation != report.Confirmation || report.Candidates == 0 {
			return ErrRetentionPreviewChanged
		}
		report.Deleted, err = applyRetention(ctx, tx, report, target, candidates, now.UTC())
		report.Confirmation = ""
		return err
	})
	if err != nil {
		return RetentionReport{}, err
	}
	return report, nil
}

func retentionCandidates(ctx context.Context, tx pgx.Tx, scope RetentionScope, now time.Time) ([]retentionCandidate, error) {
	var rows pgx.Rows
	var err error
	if scope == RetainHistory {
		rows, err = tx.Query(ctx, historyRetentionCandidates, crypto.Format,
			now.AddDate(0, 0, -automaticCheckpointDays), retentionBatchSize+1, maxAutomaticCheckpoints)
	} else {
		rows, err = tx.Query(ctx, trashRetentionCandidates, crypto.Format,
			now.AddDate(0, 0, -trashDays), retentionBatchSize+1)
	}
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[retentionCandidate])
}

func previewRetention(scope RetentionScope, target string, items []retentionCandidate) (RetentionReport, []retentionCandidate) {
	report := RetentionReport{Scope: scope, More: len(items) > retentionBatchSize}
	if report.More {
		items = items[:retentionBatchSize]
	}
	report.Candidates = len(items)
	if len(items) > 0 {
		// The hashed input contains only strings and integers.
		hash := sha256.New()
		encoder := json.NewEncoder(hash)
		_ = encoder.Encode([3]string{"drawbit-retention-v1", string(scope), target})
		for _, item := range items {
			_ = encoder.Encode([3]string{item.ID, item.CanvasID, item.AgeFrom.UTC().Format(time.RFC3339Nano)})
			_ = encoder.Encode(item.Revision)
		}
		report.Confirmation = hex.EncodeToString(hash.Sum(nil))
	}
	return report, items
}

func applyRetention(ctx context.Context, tx pgx.Tx, report RetentionReport, target string, candidates []retentionCandidate, now time.Time) (int64, error) {
	canvasIDs := make([]string, 0, len(candidates))
	ids := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		canvasIDs = append(canvasIDs, candidate.CanvasID)
		ids = append(ids, candidate.ID)
	}
	rows, err := tx.Query(ctx, `SELECT id FROM drawings WHERE id = ANY($1)
		ORDER BY id FOR UPDATE NOWAIT`, canvasIDs)
	if err != nil {
		return 0, err
	}
	// Drain the query so all selected locks are acquired before rechecking.
	if _, err := pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return 0, err
	}
	current, err := retentionCandidates(ctx, tx, report.Scope, now)
	if err != nil {
		return 0, err
	}
	rechecked, _ := previewRetention(report.Scope, target, current)
	if rechecked.Confirmation != report.Confirmation {
		return 0, ErrRetentionPreviewChanged
	}
	query := "DELETE FROM drawing_versions WHERE id = ANY($1)"
	if report.Scope == RetainTrash {
		query = "DELETE FROM drawings WHERE id = ANY($1)"
	}
	tag, err := tx.Exec(ctx, query, ids)
	if err == nil && tag.RowsAffected() != int64(len(ids)) {
		return 0, ErrRetentionPreviewChanged
	}
	return tag.RowsAffected(), err
}
