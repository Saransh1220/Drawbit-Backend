package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	aiDomain "github.com/drawbit/backend/internal/modules/ai/domain"
	aiInfra "github.com/drawbit/backend/internal/modules/ai/infrastructure"
	"github.com/drawbit/backend/internal/modules/interview/application"
	"github.com/drawbit/backend/internal/modules/interview/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresStore struct {
	pool    *pgxpool.Pool
	aiStore *aiInfra.PostgresStore
}

func NewPostgresStore(pool *pgxpool.Pool, aiStore *aiInfra.PostgresStore) *PostgresStore {
	return &PostgresStore{pool: pool, aiStore: aiStore}
}

const attemptCols = `id, owner_id, client_start_id, mode, candidate_level, question_slug, question_version, policy_version, rubric_version,
	status, stage, completed_stages, skipped_stages, stage_coverage, revision, timer_mode, active_seconds, active_since,
	last_heartbeat_at, active_segment_max_seconds, paused, deadline_at,
	constraint_id, constraint_revealed_at, constraint_acknowledged_at, shown_hints,
	latest_turn_seq, board_revision, report_status, created_at, updated_at, expires_at`

const turnCols = `id, attempt_id, request_id, turn_seq, turn_type, stage, payload_fingerprint,
	attempt_revision, board_revision, checkpoint_id, input_text,
	status, lease_expires_at, output_json, error_code, created_at, updated_at`

func isNotFound(err error) bool {
	var appErr *appErrors.AppError
	return errors.As(err, &appErr) && appErr.Code == domain.CodeNotFound
}

func scanAttempt(row pgx.Row) (domain.Attempt, error) {
	var (
		a            domain.Attempt
		completedRaw []string
		skippedRaw   []string
		coverageRaw  []byte
		hintsRaw     []byte
	)
	err := row.Scan(
		&a.ID, &a.OwnerID, &a.ClientStartID, &a.Mode, &a.CandidateLevel, &a.QuestionSlug, &a.QuestionVersion, &a.PolicyVersion, &a.RubricVersion,
		&a.Status, &a.Stage, &completedRaw, &skippedRaw, &coverageRaw, &a.Revision, &a.TimerMode, &a.ActiveSeconds, &a.ActiveSince,
		&a.LastHeartbeatAt, &a.ActiveSegmentMaxSeconds, &a.Paused, &a.DeadlineAt,
		&a.ConstraintID, &a.ConstraintRevealedAt, &a.ConstraintAcknowledgedAt, &hintsRaw,
		&a.LatestTurnSeq, &a.BoardRevision, &a.ReportStatus, &a.CreatedAt, &a.UpdatedAt, &a.ExpiresAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Attempt{}, domain.ErrNotFound()
	}
	if err != nil {
		return domain.Attempt{}, err
	}
	a.CompletedStages = make([]domain.Stage, 0, len(completedRaw))
	for _, s := range completedRaw {
		a.CompletedStages = append(a.CompletedStages, domain.Stage(s))
	}
	a.SkippedStages = make([]domain.Stage, 0, len(skippedRaw))
	for _, s := range skippedRaw {
		a.SkippedStages = append(a.SkippedStages, domain.Stage(s))
	}
	a.StageCoverage = domain.StageCoverage{}
	if len(coverageRaw) > 0 {
		_ = json.Unmarshal(coverageRaw, &a.StageCoverage)
	}
	a.ShownHints = map[domain.Stage][]domain.HintSpec{}
	if len(hintsRaw) > 0 {
		_ = json.Unmarshal(hintsRaw, &a.ShownHints)
	}
	return a, nil
}

func stagesToStrings(stages []domain.Stage) []string {
	out := make([]string, 0, len(stages))
	for _, s := range stages {
		out = append(out, string(s))
	}
	return out
}

func scanTurn(row pgx.Row) (domain.Turn, []byte, *time.Time, error) {
	var (
		t         domain.Turn
		stagePtr  *string
		fp        []byte
		leaseExp  *time.Time
		outputRaw []byte
		errCode   *string
	)
	err := row.Scan(
		&t.ID, &t.AttemptID, &t.RequestID, &t.TurnSeq, &t.TurnType, &stagePtr, &fp,
		&t.AttemptRevision, &t.BoardRevision, &t.CheckpointID, &t.InputText,
		&t.Status, &leaseExp, &outputRaw, &errCode, &t.CreatedAt, &t.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Turn{}, nil, nil, domain.ErrNotFound()
	}
	if err != nil {
		return domain.Turn{}, nil, nil, err
	}
	if stagePtr != nil {
		t.Stage = domain.Stage(*stagePtr)
	}
	if errCode != nil {
		t.ErrorCode = *errCode
	}
	if len(outputRaw) > 0 {
		var out domain.TurnOutput
		if json.Unmarshal(outputRaw, &out) == nil {
			t.Output = &out
		}
	}
	return t, fp, leaseExp, nil
}

func scanCheckpoint(row pgx.Row) (domain.Checkpoint, error) {
	var (
		cp       domain.Checkpoint
		graphRaw []byte
		sceneRaw []byte
	)
	err := row.Scan(
		&cp.ID, &cp.AttemptID, &cp.Stage, &cp.StageRevision, &cp.Skipped,
		&cp.BoardRevision, &cp.SummaryText, &graphRaw, &sceneRaw, &cp.CreatedAt,
	)
	if err != nil {
		return domain.Checkpoint{}, err
	}
	_ = json.Unmarshal(graphRaw, &cp.Graph)
	cp.Scene = json.RawMessage(sceneRaw)
	return cp, nil
}

func (s *PostgresStore) HasActivePlus(ctx context.Context, userID string) (bool, error) {
	return s.aiStore.HasActivePlus(ctx, userID)
}

func (s *PostgresStore) CreateAttempt(ctx context.Context, p application.CreateAttemptParams) (domain.Attempt, domain.Board, error) {
	var attempt domain.Attempt
	var board domain.Board

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialize per-account creation by locking the user row and enforce full (non-anonymous) account.
		var ownerCheck string
		var isAnon bool
		if err := tx.QueryRow(ctx, `SELECT id, is_anonymous FROM users WHERE id = $1 FOR UPDATE`, p.OwnerID).Scan(&ownerCheck, &isAnon); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return domain.ErrNotFound()
			}
			return err
		}
		if isAnon {
			return domain.ErrAccountRequired()
		}

		level := p.CandidateLevel
		if level == "" {
			level = domain.LevelMid
		}

		// Idempotent lookup by (owner_id, client_start_id).
		existing, err := scanAttempt(tx.QueryRow(ctx, `
			SELECT `+attemptCols+`
			FROM interview_attempts
			WHERE owner_id = $1 AND client_start_id = $2
		`, p.OwnerID, p.ClientStartID))
		if err == nil {
			if existing.QuestionSlug != p.QuestionSlug || existing.Mode != p.Mode || existing.CandidateLevel != level {
				return domain.ErrRequestConflict()
			}
			var sceneRaw []byte
			err = tx.QueryRow(ctx, `
				SELECT attempt_id, schema_version, board_revision, scene_json, element_count, updated_at
				FROM interview_boards
				WHERE attempt_id = $1 AND owner_id = $2
			`, existing.ID, p.OwnerID).Scan(&board.AttemptID, &board.SchemaVersion, &board.BoardRevision, &sceneRaw, &board.ElementCount, &board.UpdatedAt)
			if err != nil {
				return err
			}
			board.Scene = json.RawMessage(sceneRaw)
			attempt = existing
			return nil
		}
		if !isNotFound(err) {
			return err
		}

		// Enforce active resumable attempt limit.
		var activeCount int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*)
			FROM interview_attempts
			WHERE owner_id = $1 AND status IN ('active', 'finalizing') AND expires_at > $2
		`, p.OwnerID, p.Now).Scan(&activeCount); err != nil {
			return err
		}
		if activeCount >= domain.MaxActiveAttemptsPerAccount {
			return domain.ErrActiveLimit()
		}

		// Confirm (slug, version) is published in DB before creating a new attempt.
		var qPublished bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM interview_questions q
				JOIN interview_question_versions v
				  ON v.slug = q.slug AND v.version = $2
				WHERE q.slug = $1
				  AND q.lifecycle_status = 'published'
				  AND v.published_at IS NOT NULL
			)
		`, p.QuestionSlug, p.QuestionVersion).Scan(&qPublished); err != nil {
			return err
		}
		if !qPublished {
			return domain.ErrNotFound()
		}

		attemptID := uuid.NewString()
		expiresAt := p.Now.Add(domain.IncompleteAttemptTTL)
		timerMode := "stopwatch"
		if p.Mode == domain.ModeMock {
			timerMode = "countdown"
		}
		attempt, err = scanAttempt(tx.QueryRow(ctx, `
			INSERT INTO interview_attempts (
				id, owner_id, client_start_id, mode, candidate_level, question_slug, question_version, policy_version, rubric_version,
				status, stage, completed_stages, skipped_stages, revision, timer_mode, active_seconds, active_since,
				last_heartbeat_at, active_segment_max_seconds, paused,
				constraint_id, shown_hints, latest_turn_seq, board_revision, report_status,
				created_at, updated_at, expires_at
			) VALUES (
				$1, $2, $3, $4, $5, $6, $7, $8, $9,
				'active', 'brief_clarify', '{}', '{}', 1, $10, 0, $11,
				$11, $12, false,
				$13, '{}'::jsonb, 0, 0, 'none',
				$11, $11, $14
			) RETURNING `+attemptCols,
			attemptID, p.OwnerID, p.ClientStartID, string(p.Mode), string(level), p.QuestionSlug, p.QuestionVersion,
			p.PolicyVersion, p.RubricVersion, timerMode, p.Now, domain.DefaultMaxActiveSegmentSecs,
			p.ConstraintID, expiresAt,
		))
		if err != nil {
			return err
		}

		emptyScene := domain.EmptyBoardSceneJSON()
		var sceneRaw []byte
		err = tx.QueryRow(ctx, `
			INSERT INTO interview_boards (attempt_id, owner_id, schema_version, board_revision, scene_json, element_count, updated_at)
			VALUES ($1, $2, 1, 0, $3::jsonb, 0, $4)
			RETURNING attempt_id, schema_version, board_revision, scene_json, element_count, updated_at
		`, attemptID, p.OwnerID, string(emptyScene), p.Now).Scan(
			&board.AttemptID, &board.SchemaVersion, &board.BoardRevision, &sceneRaw, &board.ElementCount, &board.UpdatedAt,
		)
		if err != nil {
			return err
		}
		board.Scene = json.RawMessage(sceneRaw)

		if _, err := recomputeUserProgressTx(ctx, tx, p.OwnerID, p.QuestionSlug, p.Now); err != nil {
			return err
		}
		return nil
	})
	return attempt, board, err
}

func (s *PostgresStore) ListAttempts(ctx context.Context, ownerID string, limit int) ([]domain.AttemptSummary, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, question_slug, question_version, mode, candidate_level, status, stage, report_status,
		       paused, active_seconds, active_since, created_at, updated_at
		FROM interview_attempts
		WHERE owner_id = $1 AND expires_at > NOW()
		ORDER BY updated_at DESC
		LIMIT $2
	`, ownerID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	now := time.Now().UTC()
	out := make([]domain.AttemptSummary, 0)
	for rows.Next() {
		var (
			sum         domain.AttemptSummary
			activeSec   int
			activeSince *time.Time
		)
		if err := rows.Scan(
			&sum.ID, &sum.QuestionSlug, &sum.QuestionVer, &sum.Mode, &sum.CandidateLevel, &sum.Status, &sum.Stage,
			&sum.ReportStatus, &sum.Paused, &activeSec, &activeSince, &sum.CreatedAt, &sum.UpdatedAt,
		); err != nil {
			return nil, err
		}
		sum.ElapsedSec = domain.ComputeElapsedSeconds(domain.Attempt{
			Status:        sum.Status,
			Paused:        sum.Paused,
			ActiveSeconds: activeSec,
			ActiveSince:   activeSince,
		}, now)
		out = append(out, sum)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetLatestAttemptByQuestion(ctx context.Context, ownerID string) (map[string]domain.AttemptSummary, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (question_slug)
		       id, question_slug, question_version, mode, candidate_level, status, stage, report_status,
		       paused, active_seconds, active_since, created_at, updated_at
		FROM interview_attempts
		WHERE owner_id = $1 AND expires_at > NOW()
		ORDER BY question_slug, updated_at DESC
	`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	now := time.Now().UTC()
	res := make(map[string]domain.AttemptSummary)
	for rows.Next() {
		var (
			sum         domain.AttemptSummary
			activeSec   int
			activeSince *time.Time
		)
		if err := rows.Scan(
			&sum.ID, &sum.QuestionSlug, &sum.QuestionVer, &sum.Mode, &sum.CandidateLevel, &sum.Status, &sum.Stage,
			&sum.ReportStatus, &sum.Paused, &activeSec, &activeSince, &sum.CreatedAt, &sum.UpdatedAt,
		); err != nil {
			return nil, err
		}
		sum.ElapsedSec = domain.ComputeElapsedSeconds(domain.Attempt{
			Status:        sum.Status,
			Paused:        sum.Paused,
			ActiveSeconds: activeSec,
			ActiveSince:   activeSince,
		}, now)
		res[sum.QuestionSlug] = sum
	}
	return res, rows.Err()
}

func (s *PostgresStore) GetAttempt(ctx context.Context, ownerID, attemptID string) (domain.Attempt, error) {
	return scanAttempt(s.pool.QueryRow(ctx, `
		SELECT `+attemptCols+`
		FROM interview_attempts
		WHERE id = $1 AND owner_id = $2
	`, attemptID, ownerID))
}

func (s *PostgresStore) GetRoomData(ctx context.Context, ownerID, attemptID string) (domain.Attempt, domain.Board, []domain.Checkpoint, []domain.Turn, *domain.DebriefReport, error) {
	attempt, err := s.GetAttempt(ctx, ownerID, attemptID)
	if err != nil {
		return domain.Attempt{}, domain.Board{}, nil, nil, nil, err
	}
	board, checkpoints, turns, report, err := s.loadRoomChildren(ctx, s.pool, ownerID, attemptID)
	if err != nil {
		return domain.Attempt{}, domain.Board{}, nil, nil, nil, err
	}
	return attempt, board, checkpoints, turns, report, nil
}

type queryRunner interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (s *PostgresStore) loadRoomChildren(ctx context.Context, q queryRunner, ownerID, attemptID string) (domain.Board, []domain.Checkpoint, []domain.Turn, *domain.DebriefReport, error) {
	var board domain.Board
	var sceneRaw []byte
	err := q.QueryRow(ctx, `
		SELECT attempt_id, schema_version, board_revision, scene_json, element_count, updated_at
		FROM interview_boards
		WHERE attempt_id = $1 AND owner_id = $2
	`, attemptID, ownerID).Scan(&board.AttemptID, &board.SchemaVersion, &board.BoardRevision, &sceneRaw, &board.ElementCount, &board.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Board{}, nil, nil, nil, domain.ErrNotFound()
	}
	if err != nil {
		return domain.Board{}, nil, nil, nil, err
	}
	board.Scene = json.RawMessage(sceneRaw)

	cpRows, err := q.Query(ctx, `
		SELECT id, attempt_id, stage, stage_revision, skipped, board_revision, summary_text, graph_json, scene_json, created_at
		FROM interview_checkpoints
		WHERE attempt_id = $1 AND owner_id = $2
		ORDER BY created_at ASC
	`, attemptID, ownerID)
	if err != nil {
		return domain.Board{}, nil, nil, nil, err
	}
	defer cpRows.Close()
	checkpoints := make([]domain.Checkpoint, 0)
	for cpRows.Next() {
		cp, err := scanCheckpoint(cpRows)
		if err != nil {
			return domain.Board{}, nil, nil, nil, err
		}
		checkpoints = append(checkpoints, cp)
	}
	if err := cpRows.Err(); err != nil {
		return domain.Board{}, nil, nil, nil, err
	}

	turnRows, err := q.Query(ctx, `
		SELECT `+turnCols+`
		FROM interview_turns
		WHERE attempt_id = $1 AND owner_id = $2
		ORDER BY turn_seq ASC NULLS LAST, created_at ASC
	`, attemptID, ownerID)
	if err != nil {
		return domain.Board{}, nil, nil, nil, err
	}
	defer turnRows.Close()
	turns := make([]domain.Turn, 0)
	for turnRows.Next() {
		t, _, _, err := scanTurn(turnRows)
		if err != nil {
			return domain.Board{}, nil, nil, nil, err
		}
		turns = append(turns, t)
	}
	if err := turnRows.Err(); err != nil {
		return domain.Board{}, nil, nil, nil, err
	}

	var report *domain.DebriefReport
	var reportRaw []byte
	err = q.QueryRow(ctx, `
		SELECT report_json
		FROM interview_reports
		WHERE attempt_id = $1 AND owner_id = $2
	`, attemptID, ownerID).Scan(&reportRaw)
	if err == nil && len(reportRaw) > 0 {
		var r domain.DebriefReport
		if json.Unmarshal(reportRaw, &r) == nil {
			report = &r
		}
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return domain.Board{}, nil, nil, nil, err
	}

	return board, checkpoints, turns, report, nil
}

func (s *PostgresStore) GetTurnByRequestID(ctx context.Context, ownerID, attemptID, requestID string) (domain.Turn, domain.Attempt, *domain.DebriefReport, error) {
	attempt, err := s.GetAttempt(ctx, ownerID, attemptID)
	if err != nil {
		return domain.Turn{}, domain.Attempt{}, nil, err
	}
	turn, _, _, err := scanTurn(s.pool.QueryRow(ctx, `
		SELECT `+turnCols+`
		FROM interview_turns
		WHERE attempt_id = $1 AND owner_id = $2 AND request_id = $3
	`, attemptID, ownerID, requestID))
	if err != nil {
		return domain.Turn{}, domain.Attempt{}, nil, err
	}
	var report *domain.DebriefReport
	if turn.TurnType == domain.TurnDebrief && turn.Status == domain.TurnStatusCompleted {
		var raw []byte
		if err := s.pool.QueryRow(ctx, `SELECT report_json FROM interview_reports WHERE attempt_id = $1 AND owner_id = $2`, attemptID, ownerID).Scan(&raw); err == nil {
			var r domain.DebriefReport
			if json.Unmarshal(raw, &r) == nil {
				report = &r
			}
		}
	}
	return turn, attempt, report, nil
}

func (s *PostgresStore) GetReport(ctx context.Context, ownerID, attemptID string) (domain.Attempt, *domain.DebriefReport, error) {
	attempt, err := s.GetAttempt(ctx, ownerID, attemptID)
	if err != nil {
		return domain.Attempt{}, nil, err
	}
	var raw []byte
	err = s.pool.QueryRow(ctx, `
		SELECT report_json
		FROM interview_reports
		WHERE attempt_id = $1 AND owner_id = $2
	`, attemptID, ownerID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return attempt, nil, nil
	}
	if err != nil {
		return domain.Attempt{}, nil, err
	}
	var r domain.DebriefReport
	if err := json.Unmarshal(raw, &r); err != nil {
		return domain.Attempt{}, nil, err
	}
	return attempt, &r, nil
}

func (s *PostgresStore) SaveBoard(ctx context.Context, p application.SaveBoardParams) (domain.Board, int64, error) {
	var board domain.Board
	var attemptRev int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		attempt, err := scanAttempt(tx.QueryRow(ctx, `
			SELECT `+attemptCols+`
			FROM interview_attempts
			WHERE id = $1 AND owner_id = $2
			FOR UPDATE
		`, p.AttemptID, p.OwnerID))
		if err != nil {
			return err
		}
		if attempt.Status != domain.StatusActive {
			return domain.ErrInvalidTransition("The board is read-only after finishing the interview.")
		}
		var currentRev int64
		if err := tx.QueryRow(ctx, `
			SELECT board_revision FROM interview_boards WHERE attempt_id = $1 AND owner_id = $2 FOR UPDATE
		`, p.AttemptID, p.OwnerID).Scan(&currentRev); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return domain.ErrNotFound()
			}
			return err
		}
		if currentRev != p.BaseBoardRevision {
			return domain.ErrBoardConflict(currentRev)
		}
		nextBoardRev := currentRev + 1
		var sceneRaw []byte
		if err := tx.QueryRow(ctx, `
			UPDATE interview_boards
			SET board_revision = $3, scene_json = $4::jsonb, element_count = $5, updated_at = $6
			WHERE attempt_id = $1 AND owner_id = $2
			RETURNING attempt_id, schema_version, board_revision, scene_json, element_count, updated_at
		`, p.AttemptID, p.OwnerID, nextBoardRev, string(p.Scene), p.ElementCount, p.Now).Scan(
			&board.AttemptID, &board.SchemaVersion, &board.BoardRevision, &sceneRaw, &board.ElementCount, &board.UpdatedAt,
		); err != nil {
			return err
		}
		board.Scene = json.RawMessage(sceneRaw)

		if err := tx.QueryRow(ctx, `
			UPDATE interview_attempts
			SET board_revision = $3, last_heartbeat_at = $4, updated_at = $4, expires_at = $5
			WHERE id = $1 AND owner_id = $2
			RETURNING revision
		`, p.AttemptID, p.OwnerID, nextBoardRev, p.Now, p.Now.Add(domain.IncompleteAttemptTTL)).Scan(&attemptRev); err != nil {
			return err
		}
		return nil
	})
	return board, attemptRev, err
}

func (s *PostgresStore) ApplyAction(ctx context.Context, p application.ApplyActionParams) (domain.Attempt, *domain.Checkpoint, error) {
	var updated domain.Attempt
	var createdCP *domain.Checkpoint

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		attempt, err := scanAttempt(tx.QueryRow(ctx, `
			SELECT `+attemptCols+`
			FROM interview_attempts
			WHERE id = $1 AND owner_id = $2
			FOR UPDATE
		`, p.AttemptID, p.OwnerID))
		if err != nil {
			return err
		}
		if p.Action != domain.ActionHeartbeat && p.ExpectedRevision > 0 && attempt.Revision != p.ExpectedRevision {
			return domain.ErrRevisionConflict(attempt.Revision)
		}
		if err := domain.ValidateAction(attempt, p.Action); err != nil {
			return err
		}

		// Background heartbeats only refresh last_heartbeat_at without bumping revision,
		// updated_at, or extending TTL on idle open tabs.
		if p.Action == domain.ActionHeartbeat {
			if attempt.Status != domain.StatusActive {
				updated = attempt
				return nil
			}
			updated, err = scanAttempt(tx.QueryRow(ctx, `
				UPDATE interview_attempts
				SET last_heartbeat_at = $3
				WHERE id = $1 AND owner_id = $2
				RETURNING `+attemptCols,
				attempt.ID, p.OwnerID, p.Now,
			))
			return err
		}

		nextStage := attempt.Stage
		nextStatus := attempt.Status
		nextPaused := attempt.Paused
		nextActiveSec := attempt.ActiveSeconds
		nextActiveSince := attempt.ActiveSince
		nextLastHeartbeat := p.Now
		nextSkipped := append([]domain.Stage(nil), attempt.SkippedStages...)
		nextHints := attempt.ShownHints
		if nextHints == nil {
			nextHints = map[domain.Stage][]domain.HintSpec{}
		}
		nextReportStatus := attempt.ReportStatus
		nextConstraintRev := attempt.ConstraintRevealedAt
		nextConstraintAck := attempt.ConstraintAcknowledgedAt
		nextExpires := p.Now.Add(domain.IncompleteAttemptTTL)
		bumpRev := true
		recomputeProgress := false

		switch p.Action {
		case domain.ActionPause:
			if attempt.Paused {
				updated = attempt
				return nil
			}
			nextActiveSec = domain.ComputeElapsedSeconds(attempt, p.Now)
			nextActiveSince = nil
			nextPaused = true
			recomputeProgress = true
		case domain.ActionResume:
			if !attempt.Paused {
				updated = attempt
				return nil
			}
			t := p.Now
			nextActiveSince = &t
			nextPaused = false
		case domain.ActionAcknowledgeConstraint:
			if attempt.ConstraintAcknowledgedAt != nil {
				updated = attempt
				return nil
			}
			t := p.Now
			nextConstraintAck = &t
		case domain.ActionShowHint:
			st := p.HintStage
			if st == "" {
				st = attempt.Stage
			}
			shownCount := len(nextHints[st])
			if p.ExpectedHintCount != nil {
				if *p.ExpectedHintCount < shownCount {
					// Idempotent retry for a hint already revealed.
					updated = attempt
					return nil
				}
				if *p.ExpectedHintCount > shownCount {
					return domain.ErrRevisionConflict(attempt.Revision)
				}
			}
			if shownCount >= len(p.StageHints) {
				updated = attempt
				return nil
			}
			nextHints[st] = append(nextHints[st], p.StageHints[shownCount])
		case domain.ActionAdvanceStage:
			ns, ok := domain.NextStage(attempt.Stage)
			if !ok {
				return domain.ErrInvalidTransition("Already on final stage.")
			}
			nextStage = ns
		case domain.ActionSkipStage:
			ns, ok := domain.NextStage(attempt.Stage)
			if !ok {
				return domain.ErrInvalidTransition("Cannot skip final stage.")
			}
			var scene []byte
			if err := tx.QueryRow(ctx, `
				SELECT scene_json FROM interview_boards WHERE attempt_id = $1 AND owner_id = $2
			`, attempt.ID, attempt.OwnerID).Scan(&scene); err != nil {
				return err
			}
			cp, err := insertCheckpointTx(ctx, tx, attempt, attempt.Stage, true, "Stage skipped by candidate.", attempt.BoardRevision, scene, p.Now)
			if err != nil {
				return err
			}
			createdCP = &cp
			nextSkipped = domain.AddSkippedStage(nextSkipped, attempt.Stage)
			nextStage = ns
		case domain.ActionReturnPreviousStage:
			ps, ok := domain.PreviousStage(attempt.Stage)
			if !ok {
				return domain.ErrInvalidTransition("Already on first stage.")
			}
			nextStage = ps
		case domain.ActionFinish:
			if attempt.Status == domain.StatusFinalizing {
				updated = attempt
				return nil
			}
			nextActiveSec = domain.ComputeElapsedSeconds(attempt, p.Now)
			nextActiveSince = nil
			nextPaused = true
			nextStatus = domain.StatusFinalizing
			nextReportStatus = domain.ReportPending
			recomputeProgress = true
			// Cancel any in-flight interactive turn by failing it atomically on finish.
			_, _ = tx.Exec(ctx, `
				UPDATE interview_turns
				SET status = 'failed', error_code = 'INTERVIEW_INVALIDATED', lease_expires_at = NULL, updated_at = $2
				WHERE attempt_id = $1 AND status = 'pending'
			`, attempt.ID, p.Now)
		}

		if p.ConstraintView != nil && nextConstraintRev == nil {
			t := p.ConstraintView.RevealedAt
			nextConstraintRev = &t
		}

		hintsJSON, _ := json.Marshal(nextHints)
		nextRev := attempt.Revision
		if bumpRev {
			nextRev++
		}
		updated, err = scanAttempt(tx.QueryRow(ctx, `
			UPDATE interview_attempts
			SET status = $3, stage = $4, skipped_stages = $5, revision = $6,
			    active_seconds = $7, active_since = $8, last_heartbeat_at = $9, paused = $10,
			    constraint_revealed_at = $11, constraint_acknowledged_at = $12,
			    shown_hints = $13::jsonb, report_status = $14, updated_at = $15, expires_at = $16
			WHERE id = $1 AND owner_id = $2
			RETURNING `+attemptCols,
			attempt.ID, p.OwnerID, string(nextStatus), string(nextStage), stagesToStrings(nextSkipped), nextRev,
			nextActiveSec, nextActiveSince, nextLastHeartbeat, nextPaused,
			nextConstraintRev, nextConstraintAck,
			string(hintsJSON), string(nextReportStatus), p.Now, nextExpires,
		))
		if err != nil {
			return err
		}
		if recomputeProgress {
			if _, err := recomputeUserProgressTx(ctx, tx, p.OwnerID, attempt.QuestionSlug, p.Now); err != nil {
				return err
			}
		}
		return nil
	})
	return updated, createdCP, err
}

func insertCheckpointTx(ctx context.Context, tx pgx.Tx, attempt domain.Attempt, stage domain.Stage, skipped bool, summary string, boardRev int64, sceneRaw []byte, now time.Time) (domain.Checkpoint, error) {
	var stageRev int
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(stage_revision), 0) + 1
		FROM interview_checkpoints
		WHERE attempt_id = $1 AND stage = $2
	`, attempt.ID, string(stage)).Scan(&stageRev); err != nil {
		return domain.Checkpoint{}, err
	}
	graph := domain.ProjectBoardGraphFromScene(json.RawMessage(sceneRaw))
	graphJSON, _ := json.Marshal(graph)
	cpID := uuid.NewString()
	return scanCheckpoint(tx.QueryRow(ctx, `
		INSERT INTO interview_checkpoints (
			id, attempt_id, owner_id, stage, stage_revision, skipped,
			board_revision, summary_text, graph_json, scene_json, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10::jsonb, $11)
		RETURNING id, attempt_id, stage, stage_revision, skipped, board_revision, summary_text, graph_json, scene_json, created_at
	`, cpID, attempt.ID, attempt.OwnerID, string(stage), stageRev, skipped, boardRev, summary, string(graphJSON), string(sceneRaw), now))
}

func (s *PostgresStore) ClaimTurn(ctx context.Context, p application.ClaimTurnParams) (application.ClaimTurnResult, error) {
	var res application.ClaimTurnResult
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// 1. Lock user FIRST to preserve shared lock order across billing, AI, and interview.
		var ownerCheck string
		if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id = $1 FOR UPDATE`, p.OwnerID).Scan(&ownerCheck); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return domain.ErrNotFound()
			}
			return err
		}

		// 2. Lock attempt row.
		attempt, err := scanAttempt(tx.QueryRow(ctx, `
			SELECT `+attemptCols+`
			FROM interview_attempts
			WHERE id = $1 AND owner_id = $2
			FOR UPDATE
		`, p.AttemptID, p.OwnerID))
		if err != nil {
			return err
		}

		// 3. Check idempotent turn record for (attempt_id, request_id) BEFORE charging or admission.
		existingTurn, existingFP, existingLease, err := scanTurn(tx.QueryRow(ctx, `
			SELECT `+turnCols+`
			FROM interview_turns
			WHERE attempt_id = $1 AND owner_id = $2 AND request_id = $3
			FOR UPDATE
		`, p.AttemptID, p.OwnerID, p.RequestID))
		turnExists := err == nil
		if err != nil && !isNotFound(err) {
			return err
		}
		if turnExists {
			if !bytes.Equal(existingFP, p.Fingerprint[:]) {
				return domain.ErrRequestConflict()
			}
			switch existingTurn.Status {
			case domain.TurnStatusCompleted:
				board, cps, turns, report, loadErr := s.loadRoomChildren(ctx, tx, p.OwnerID, p.AttemptID)
				if loadErr != nil {
					return loadErr
				}
				res.Outcome = application.ClaimReplay
				res.Turn = existingTurn
				res.Attempt = attempt
				res.Board = board
				res.Checkpoints = cps
				res.Turns = turns
				res.Report = report
				return nil
			case domain.TurnStatusPending:
				if existingLease != nil && existingLease.After(p.Now) {
					return domain.ErrRequestInProgress()
				}
				// Lease expired: reclaim cleanly below.
			case domain.TurnStatusFailed:
				// Caller retried same ID after failure: allow re-claim.
			}
		}

		// 4. Validate attempt state and revisions before admission or creating/reclaiming a pending turn.
		if err := domain.ValidateTurnAllowed(attempt, p.TurnType); err != nil {
			return err
		}
		if attempt.Revision != p.AttemptRevision {
			return domain.ErrRevisionConflict(attempt.Revision)
		}
		var submittedScene []byte
		if turnExists && p.TurnType == domain.TurnCheckpoint {
			if err := tx.QueryRow(ctx, `
				SELECT submitted_scene FROM interview_turns WHERE id = $1
			`, existingTurn.ID).Scan(&submittedScene); err != nil {
				return err
			}
		}
		if p.TurnType != domain.TurnDebrief && len(submittedScene) == 0 && attempt.BoardRevision != p.BoardRevision {
			return domain.ErrBoardConflict(attempt.BoardRevision)
		}
		if p.TurnType == domain.TurnCheckpoint && len(submittedScene) == 0 {
			if err := tx.QueryRow(ctx, `
				SELECT scene_json FROM interview_boards
				WHERE attempt_id = $1 AND owner_id = $2 AND board_revision = $3
			`, p.AttemptID, p.OwnerID, p.BoardRevision).Scan(&submittedScene); err != nil {
				return err
			}
		}

		if p.TurnType == domain.TurnCheckpoint && p.InputText == "" &&
			!domain.ProjectBoardGraphFromScene(submittedScene).HasAnswerEvidence() {
			return domain.ErrValidation("Add a label or bound connector, or describe your diagram in the answer.")
		}

		// Enforce server-owned per-stage clarification cap from committed rows before admission.
		if p.TurnType == domain.TurnClarification && p.MaxClarifications > 0 {
			var used int
			if err := tx.QueryRow(ctx, `
				SELECT COUNT(*)
				FROM interview_turns
				WHERE attempt_id = $1 AND owner_id = $2 AND stage = $3 AND turn_type = 'clarification' AND status = 'completed'
			`, p.AttemptID, p.OwnerID, string(attempt.Stage)).Scan(&used); err != nil {
				return err
			}
			if used >= p.MaxClarifications {
				return domain.ErrStageCapReached("You've used all clarifying questions for this step. Submit your answer to move forward.")
			}
		}

		// 5. Admit AI credit slot only after turn state and replay checks pass.
		if p.Chargeable {
			adm, err := s.aiStore.AdmitInTx(ctx, tx, p.OwnerID, p.RequestID, aiDomain.ModeInterview, p.Fingerprint, p.MonthlyCredits, p.Now)
			if err != nil {
				return err
			}
			if adm.Outcome == aiDomain.AdmissionReplay {
				return domain.ErrRequestConflict()
			}
			res.AdmissionMonth = adm.AdmissionMonth
			res.Credits = adm.Credits
		}

		// 5. Expire any abandoned stale pending turn on this attempt; reject if another active turn is running.
		var activePendingID, activePendingReqID string
		var activeLease *time.Time
		err = tx.QueryRow(ctx, `
			SELECT id, request_id, lease_expires_at
			FROM interview_turns
			WHERE attempt_id = $1 AND owner_id = $2 AND status = 'pending' AND request_id <> $3
			FOR UPDATE
		`, p.AttemptID, p.OwnerID, p.RequestID).Scan(&activePendingID, &activePendingReqID, &activeLease)
		if err == nil {
			if activeLease != nil && activeLease.After(p.Now) {
				return domain.ErrRequestInProgress()
			}
			if _, err := tx.Exec(ctx, `
				UPDATE interview_turns
				SET status = 'failed', error_code = 'INTERVIEW_LEASE_EXPIRED', lease_expires_at = NULL, lease_id = NULL, updated_at = $2
				WHERE id = $1 AND owner_id = $3
			`, activePendingID, p.Now, p.OwnerID); err != nil {
				return err
			}
			if err := s.aiStore.FailInTx(ctx, tx, p.OwnerID, activePendingReqID, "INTERVIEW_LEASE_EXPIRED", p.Now); err != nil {
				return err
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		// 6. Insert or reset turn row as pending.
		leaseExp := p.Now.Add(domain.PendingTurnLeaseTTL)
		leaseID := uuid.NewString()
		var claimedTurn domain.Turn
		if turnExists {
			claimedTurn, _, _, err = scanTurn(tx.QueryRow(ctx, `
				UPDATE interview_turns
				SET turn_type = $4, stage = $5, payload_fingerprint = $6, attempt_revision = $7, board_revision = $8,
				    input_text = $9, status = 'pending', lease_expires_at = $10,
				    output_json = NULL, error_code = NULL, updated_at = $11,
				    lease_id = $12, submitted_scene = $13::jsonb
				WHERE attempt_id = $1 AND owner_id = $2 AND request_id = $3
				RETURNING `+turnCols,
				p.AttemptID, p.OwnerID, p.RequestID, string(p.TurnType), string(attempt.Stage), p.Fingerprint[:],
				p.AttemptRevision, p.BoardRevision, p.InputText, leaseExp, p.Now, leaseID, submittedScene))
		} else {
			turnID := uuid.NewString()
			claimedTurn, _, _, err = scanTurn(tx.QueryRow(ctx, `
				INSERT INTO interview_turns (
					id, attempt_id, owner_id, request_id, turn_type, stage, payload_fingerprint,
					attempt_revision, board_revision, input_text, status, lease_expires_at,
					created_at, updated_at, lease_id, submitted_scene
				) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'pending', $11, $12, $12, $13, $14::jsonb)
				RETURNING `+turnCols,
				turnID, p.AttemptID, p.OwnerID, p.RequestID, string(p.TurnType), string(attempt.Stage), p.Fingerprint[:],
				p.AttemptRevision, p.BoardRevision, p.InputText, leaseExp, p.Now, leaseID, submittedScene))
		}
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return domain.ErrRequestInProgress()
			}
			return err
		}

		// For debrief retries, mark report_status back to pending while claiming.
		if p.TurnType == domain.TurnDebrief && attempt.ReportStatus == domain.ReportFailed {
			if _, err := tx.Exec(ctx, `
				UPDATE interview_attempts
				SET report_status = 'pending', updated_at = $2
				WHERE id = $1 AND owner_id = $3
			`, attempt.ID, p.Now, p.OwnerID); err != nil {
				return err
			}
			attempt.ReportStatus = domain.ReportPending
		}

		board, cps, turns, report, err := s.loadRoomChildren(ctx, tx, p.OwnerID, p.AttemptID)
		if err != nil {
			return err
		}
		if len(submittedScene) != 0 {
			board.Scene = json.RawMessage(submittedScene)
			board.BoardRevision = claimedTurn.BoardRevision
		}
		res.Outcome = application.ClaimGranted
		res.LeaseID = leaseID
		res.LeaseExpiresAt = leaseExp
		res.Turn = claimedTurn
		res.Attempt = attempt
		res.Board = board
		res.Checkpoints = cps
		res.Turns = turns
		res.Report = report
		return nil
	})
	return res, err
}

func (s *PostgresStore) CommitTurn(ctx context.Context, p application.CommitTurnParams) (application.CommitTurnResult, error) {
	var res application.CommitTurnResult
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// 1. Lock user & settle AI credit FIRST in the same transaction.
		if p.Chargeable {
			credits, err := s.aiStore.CompleteInTx(ctx, tx, p.OwnerID, p.RequestID, p.AdmissionMonth, p.MonthlyCredits, p.Now)
			if err != nil {
				return err
			}
			res.Credits = credits
		}

		// 2. Lock attempt and verify revision & active status.
		attempt, err := scanAttempt(tx.QueryRow(ctx, `
			SELECT `+attemptCols+`
			FROM interview_attempts
			WHERE id = $1 AND owner_id = $2
			FOR UPDATE
		`, p.AttemptID, p.OwnerID))
		if err != nil {
			return err
		}
		if attempt.Status != domain.StatusActive || attempt.Revision != p.ExpectedRevision {
			return domain.ErrRevisionConflict(attempt.Revision)
		}

		// 3. Verify pending turn lease.
		turn, _, leaseExp, err := scanTurn(tx.QueryRow(ctx, `
			SELECT `+turnCols+`
			FROM interview_turns
			WHERE attempt_id = $1 AND owner_id = $2 AND request_id = $3 AND lease_id = $4
			FOR UPDATE
		`, p.AttemptID, p.OwnerID, p.RequestID, p.LeaseID))
		if err != nil {
			return err
		}
		if turn.Status != domain.TurnStatusPending || leaseExp == nil || !leaseExp.After(p.Now) {
			return domain.ErrInvalidTransition("The turn lease expired or was invalidated before commit.")
		}

		// 4. Optional immutable checkpoint creation on checkpoint turns.
		var cpID *string
		nextCompleted := attempt.CompletedStages
		nextSkipped := attempt.SkippedStages
		if p.CreateCheckpoint {
			var scene []byte
			if err := tx.QueryRow(ctx, `
				SELECT submitted_scene FROM interview_turns WHERE id = $1
			`, turn.ID).Scan(&scene); err != nil {
				return err
			}
			if len(scene) == 0 {
				return domain.ErrInvalidTransition("No submitted board is available for this review.")
			}
			cp, err := insertCheckpointTx(ctx, tx, attempt, p.CheckpointStage, false, p.CheckpointSummary, turn.BoardRevision, scene, p.Now)
			if err != nil {
				return err
			}
			res.Checkpoint = &cp
			cpID = &cp.ID
			nextCompleted = domain.AddCompletedStage(nextCompleted, p.CheckpointStage)
			nextSkipped = domain.RemoveSkippedStage(nextSkipped, p.CheckpointStage)
		}

		// 5. Optional deterministic constraint reveal (at most once) + auto-advance + auto-hint.
		nextStage := attempt.Stage
		if p.AdvanceToStage != "" && domain.IsValidStage(p.AdvanceToStage) && p.AdvanceToStage != attempt.Stage {
			nextStage = p.AdvanceToStage
		}
		nextCoverage := attempt.StageCoverage
		if p.StageCoverage != nil {
			nextCoverage = p.StageCoverage
		}
		nextHints := map[domain.Stage][]domain.HintSpec{}
		for st, hs := range attempt.ShownHints {
			nextHints[st] = append([]domain.HintSpec(nil), hs...)
		}
		nextConstraintRev := attempt.ConstraintRevealedAt
		out := p.Output
		if p.RevealConstraintID != "" && attempt.ConstraintID == p.RevealConstraintID && attempt.ConstraintRevealedAt == nil && p.ConstraintView != nil {
			t := p.ConstraintView.RevealedAt
			nextConstraintRev = &t
			out.ConstraintAdded = p.ConstraintView
			res.Constraint = p.ConstraintView
		}
		if p.AutoHintOnConstraint && nextStage == domain.StageDeepDive && nextStage != attempt.Stage && len(p.NextStageHints) > 0 && len(nextHints[domain.StageDeepDive]) == 0 {
			nextHints[domain.StageDeepDive] = []domain.HintSpec{p.NextStageHints[0]}
			out.AutoHintRevealed = true
		} else if p.RevealNextHintOnMiss && nextStage == attempt.Stage && len(p.CurrentStageHints) > 0 {
			curShown := len(nextHints[attempt.Stage])
			if curShown < len(p.CurrentStageHints) {
				nextHints[attempt.Stage] = append(nextHints[attempt.Stage], p.CurrentStageHints[curShown])
				out.AutoHintRevealed = true
			}
		}
		if p.Chargeable {
			rem := res.Credits.Remaining
			lim := res.Credits.Limit
			out.CreditsRemaining = &rem
			out.CreditsLimit = &lim
			if !res.Credits.ResetAt.IsZero() {
				r := res.Credits.ResetAt.UTC()
				out.CreditsResetAt = &r
			}
		}

		nextSeq := attempt.LatestTurnSeq + 1
		outJSON, _ := json.Marshal(out)
		committedTurn, _, _, err := scanTurn(tx.QueryRow(ctx, `
			UPDATE interview_turns
			SET turn_seq = $4, checkpoint_id = $5, status = 'completed',
			    lease_expires_at = NULL, lease_id = NULL, submitted_scene = NULL, output_json = $6::jsonb, error_code = NULL, updated_at = $7
			WHERE attempt_id = $1 AND owner_id = $2 AND request_id = $3
			RETURNING `+turnCols,
			p.AttemptID, p.OwnerID, p.RequestID, nextSeq, cpID, string(outJSON), p.Now))
		if err != nil {
			return err
		}

		coverageJSON, _ := json.Marshal(nextCoverage)
		hintsJSON, _ := json.Marshal(nextHints)
		updatedAttempt, err := scanAttempt(tx.QueryRow(ctx, `
			UPDATE interview_attempts
			SET stage = $3,
			    completed_stages = $4,
			    skipped_stages = $5,
			    stage_coverage = $6::jsonb,
			    shown_hints = $7::jsonb,
			    revision = revision + 1,
			    constraint_revealed_at = $8,
			    latest_turn_seq = $9,
			    last_heartbeat_at = $10,
			    updated_at = $10,
			    expires_at = $11
			WHERE id = $1 AND owner_id = $2
			RETURNING `+attemptCols,
			attempt.ID, p.OwnerID, string(nextStage), stagesToStrings(nextCompleted), stagesToStrings(nextSkipped),
			string(coverageJSON), string(hintsJSON), nextConstraintRev,
			nextSeq, p.Now, p.Now.Add(domain.IncompleteAttemptTTL),
		))
		if err != nil {
			return err
		}
		if _, err := recomputeUserProgressTx(ctx, tx, p.OwnerID, attempt.QuestionSlug, p.Now); err != nil {
			return err
		}
		res.Attempt = updatedAttempt
		res.Turn = committedTurn
		return nil
	})
	return res, err
}

func (s *PostgresStore) CommitDebrief(ctx context.Context, p application.CommitDebriefParams) (application.CommitDebriefResult, error) {
	var res application.CommitDebriefResult
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if p.Chargeable {
			credits, err := s.aiStore.CompleteInTx(ctx, tx, p.OwnerID, p.RequestID, p.AdmissionMonth, p.MonthlyCredits, p.Now)
			if err != nil {
				return err
			}
			res.Credits = credits
		}

		attempt, err := scanAttempt(tx.QueryRow(ctx, `
			SELECT `+attemptCols+`
			FROM interview_attempts
			WHERE id = $1 AND owner_id = $2
			FOR UPDATE
		`, p.AttemptID, p.OwnerID))
		if err != nil {
			return err
		}
		if attempt.Status != domain.StatusFinalizing || attempt.Revision != p.ExpectedRevision {
			return domain.ErrRevisionConflict(attempt.Revision)
		}
		turn, _, leaseExp, err := scanTurn(tx.QueryRow(ctx, `
			SELECT `+turnCols+`
			FROM interview_turns
			WHERE attempt_id = $1 AND owner_id = $2 AND request_id = $3 AND lease_id = $4
			FOR UPDATE
		`, p.AttemptID, p.OwnerID, p.RequestID, p.LeaseID))
		if err != nil {
			return err
		}
		if turn.Status != domain.TurnStatusPending || leaseExp == nil || !leaseExp.After(p.Now) {
			return domain.ErrInvalidTransition("The debrief lease expired or was invalidated.")
		}

		reportJSON, _ := json.Marshal(p.Report)
		if _, err := tx.Exec(ctx, `
			INSERT INTO interview_reports (
				attempt_id, owner_id, question_slug, question_version, rubric_version,
				request_id, input_checkpoint_ids, report_json, created_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7::uuid[], $8::jsonb, $9)
		`, attempt.ID, p.OwnerID, p.Report.QuestionSlug, p.Report.QuestionVersion, p.Report.RubricVersion,
			p.RequestID, p.Report.InputCheckpointIDs, string(reportJSON), p.Now); err != nil {
			return err
		}

		out := p.Output
		out.ReportReady = true
		if p.Chargeable {
			rem := res.Credits.Remaining
			lim := res.Credits.Limit
			out.CreditsRemaining = &rem
			out.CreditsLimit = &lim
			if !res.Credits.ResetAt.IsZero() {
				r := res.Credits.ResetAt.UTC()
				out.CreditsResetAt = &r
			}
		}
		nextSeq := attempt.LatestTurnSeq + 1
		outJSON, _ := json.Marshal(out)
		committedTurn, _, _, err := scanTurn(tx.QueryRow(ctx, `
			UPDATE interview_turns
			SET turn_seq = $4, status = 'completed', lease_expires_at = NULL, lease_id = NULL,
			    output_json = $5::jsonb, error_code = NULL, updated_at = $6
			WHERE attempt_id = $1 AND owner_id = $2 AND request_id = $3
			RETURNING `+turnCols,
			attempt.ID, p.OwnerID, p.RequestID, nextSeq, string(outJSON), p.Now))
		if err != nil {
			return err
		}

		updatedAttempt, err := scanAttempt(tx.QueryRow(ctx, `
			UPDATE interview_attempts
			SET status = 'completed',
			    report_status = 'ready',
			    revision = revision + 1,
			    latest_turn_seq = $3,
			    paused = true,
			    active_since = NULL,
			    updated_at = $4,
			    expires_at = $5
			WHERE id = $1 AND owner_id = $2
			RETURNING `+attemptCols,
			attempt.ID, p.OwnerID, nextSeq, p.Now, p.Now.Add(domain.CompletedAttemptTTL),
		))
		if err != nil {
			return err
		}
		if _, err := recomputeUserProgressTx(ctx, tx, p.OwnerID, attempt.QuestionSlug, p.Now); err != nil {
			return err
		}
		res.Attempt = updatedAttempt
		res.Turn = committedTurn
		res.Report = p.Report
		return nil
	})
	return res, err
}

func (s *PostgresStore) FailTurn(ctx context.Context, ownerID, attemptID, requestID, leaseID, errorCode string, isDebrief bool, now time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var lockedOwner string
		if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id = $1 FOR UPDATE`, ownerID).Scan(&lockedOwner); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			UPDATE interview_turns
			SET status = 'failed', error_code = $4, lease_expires_at = NULL, lease_id = NULL, updated_at = $5
			WHERE attempt_id = $1 AND owner_id = $2 AND request_id = $3 AND status = 'pending' AND lease_id = $6
		`, attemptID, ownerID, requestID, errorCode, now, leaseID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if err := s.aiStore.FailInTx(ctx, tx, ownerID, requestID, errorCode, now); err != nil {
			return err
		}
		if isDebrief {
			_, err = tx.Exec(ctx, `
				UPDATE interview_attempts
				SET report_status = 'failed', updated_at = $3
				WHERE id = $1 AND owner_id = $2 AND status = 'finalizing'
			`, attemptID, ownerID, now)
		}
		return err
	})
}

func (s *PostgresStore) RevealConstraint(ctx context.Context, ownerID, attemptID, constraintID string, now time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE interview_attempts
		SET constraint_revealed_at = $4,
		    revision = revision + 1,
		    updated_at = $4
		WHERE id = $1
		  AND owner_id = $2
		  AND status = 'active'
		  AND constraint_id = $3
		  AND constraint_revealed_at IS NULL
	`, attemptID, ownerID, constraintID, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *PostgresStore) DeleteAttempt(ctx context.Context, ownerID, attemptID string) error {
	now := time.Now().UTC()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var questionSlug string
		err := tx.QueryRow(ctx, `
			DELETE FROM interview_attempts
			WHERE id = $1 AND owner_id = $2
			RETURNING question_slug
		`, attemptID, ownerID).Scan(&questionSlug)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNotFound()
		}
		if err != nil {
			return err
		}
		_, err = recomputeUserProgressTx(ctx, tx, ownerID, questionSlug, now)
		return err
	})
}

func (s *PostgresStore) PurgeExpired(ctx context.Context, now time.Time, batchLimit int) (int64, error) {
	if batchLimit <= 0 || batchLimit > 1000 {
		batchLimit = 200
	}
	var deleted int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			DELETE FROM interview_attempts
			WHERE id IN (
				SELECT id FROM interview_attempts
				WHERE expires_at <= $1
				ORDER BY expires_at ASC
				LIMIT $2
			)
			RETURNING owner_id, question_slug
		`, now, batchLimit)
		if err != nil {
			return fmt.Errorf("purge expired interview attempts: %w", err)
		}
		type pair struct{ ownerID, slug string }
		seen := make(map[pair]bool)
		var affected []pair
		for rows.Next() {
			var p pair
			if err := rows.Scan(&p.ownerID, &p.slug); err != nil {
				rows.Close()
				return err
			}
			deleted++
			if !seen[p] {
				seen[p] = true
				affected = append(affected, p)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, p := range affected {
			if _, err := recomputeUserProgressTx(ctx, tx, p.ownerID, p.slug, now); err != nil {
				return err
			}
		}
		return nil
	})
	return deleted, err
}
