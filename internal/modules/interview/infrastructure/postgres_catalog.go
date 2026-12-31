package infrastructure

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/drawbit/backend/internal/modules/interview/application"
	"github.com/drawbit/backend/internal/modules/interview/domain"
	"github.com/jackc/pgx/v5"
)

var validSlugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

func isValidSlug(slug string) bool {
	return len(slug) >= 2 && len(slug) <= 80 && validSlugPattern.MatchString(slug)
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

func topicsToStrings(topics []domain.Topic) []string {
	out := make([]string, 0, len(topics))
	for _, t := range topics {
		out = append(out, string(t))
	}
	return out
}

func stringsToTopics(raw []string) []domain.Topic {
	out := make([]domain.Topic, 0, len(raw))
	for _, s := range raw {
		out = append(out, domain.Topic(s))
	}
	return out
}

func modesToStrings(modes []domain.Mode) []string {
	out := make([]string, 0, len(modes))
	for _, m := range modes {
		out = append(out, string(m))
	}
	return out
}

func stringsToModes(raw []string) []domain.Mode {
	out := make([]domain.Mode, 0, len(raw))
	for _, s := range raw {
		out = append(out, domain.Mode(s))
	}
	return out
}

type pageCursor struct {
	Offset int `json:"o"`
}

func decodeCursor(raw string) (int, error) {
	if raw == "" {
		return 0, nil
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return 0, domain.ErrInvalidRequest("Invalid pagination cursor.")
	}
	var c pageCursor
	if err := json.Unmarshal(data, &c); err != nil || c.Offset < 0 || c.Offset > 10000 {
		return 0, domain.ErrInvalidRequest("Invalid pagination cursor.")
	}
	return c.Offset, nil
}

func encodeCursor(offset int) string {
	data, _ := json.Marshal(pageCursor{Offset: offset})
	return base64.RawURLEncoding.EncodeToString(data)
}

// SeedCatalog idempotently upserts versioned question manifests into public and private tables.
// It refuses to silently mutate an existing immutable (slug, version) whose content checksum differs.
func (s *PostgresStore) SeedCatalog(ctx context.Context, manifests []domain.QuestionManifest, now time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, q := range manifests {
			status := q.EffectiveLifecycleStatus()
			checksum := q.Checksum()
			sortOrder := q.SortOrder
			if sortOrder <= 0 {
				sortOrder = 100
			}
			var latestPub *int
			var pubAt *time.Time
			if status == domain.LifecyclePublished {
				v := q.Version
				latestPub = &v
				t := now.UTC()
				pubAt = &t
			}

			if _, err := tx.Exec(ctx, `
				INSERT INTO interview_questions (
					slug, lifecycle_status, sort_order, latest_published_version,
					title, summary, difficulty, estimated_minutes, topics, created_at, updated_at
				) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)
				ON CONFLICT (slug) DO UPDATE SET
					lifecycle_status = CASE
						WHEN interview_questions.lifecycle_status IN ('withdrawn', 'safety_withdrawn')
						THEN interview_questions.lifecycle_status
						ELSE EXCLUDED.lifecycle_status
					END,
					sort_order = EXCLUDED.sort_order,
					latest_published_version = CASE
						WHEN EXCLUDED.latest_published_version IS NULL
						THEN interview_questions.latest_published_version
						ELSE GREATEST(COALESCE(interview_questions.latest_published_version, 0), EXCLUDED.latest_published_version)
					END,
					title = EXCLUDED.title,
					summary = EXCLUDED.summary,
					difficulty = EXCLUDED.difficulty,
					estimated_minutes = EXCLUDED.estimated_minutes,
					topics = EXCLUDED.topics,
					updated_at = EXCLUDED.updated_at
			`, q.Slug, string(status), sortOrder, latestPub, q.Title, q.Summary, string(q.Difficulty), q.EstimatedMinutes, topicsToStrings(q.Topics), now.UTC()); err != nil {
				return fmt.Errorf("upsert interview_questions %s: %w", q.Slug, err)
			}

			if status == domain.LifecycleUpcoming {
				continue
			}

			var existingChecksum string
			err := tx.QueryRow(ctx, `
				SELECT content_checksum
				FROM interview_question_versions
				WHERE slug = $1 AND version = $2
			`, q.Slug, q.Version).Scan(&existingChecksum)
			if err == nil {
				existingChecksum = strings.TrimSpace(existingChecksum)
				if existingChecksum != checksum {
					return fmt.Errorf("interview question %s@%d already exists with different content checksum (existing=%s new=%s); publish a new version instead of mutating", q.Slug, q.Version, existingChecksum, checksum)
				}
				continue
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("check interview_question_versions %s@%d: %w", q.Slug, q.Version, err)
			}

			pub := q.ProjectPublic()
			goalsJSON, _ := json.Marshal(pub.CandidateGoals)
			stagesJSON, _ := json.Marshal(pub.Stages)
			hintCountsJSON, _ := json.Marshal(pub.HintCounts)
			refs := pub.References
			if refs == nil {
				refs = []domain.PublicReference{}
			}
			refsJSON, _ := json.Marshal(refs)
			nextSlugs := q.NextPracticeSlugs
			if nextSlugs == nil {
				nextSlugs = []string{}
			}

			if _, err := tx.Exec(ctx, `
				INSERT INTO interview_question_versions (
					slug, version, policy_version, rubric_version, published_at,
					title, summary, brief, starting_instructions,
					candidate_goals, stages_json, hint_counts_json, references_json,
					modes_available, next_practice_slugs, content_checksum
				) VALUES (
					$1, $2, $3, $4, $5,
					$6, $7, $8, $9,
					$10::jsonb, $11::jsonb, $12::jsonb, $13::jsonb,
					$14, $15, $16
				)
			`, q.Slug, q.Version, q.PolicyVersion, q.RubricVersion, pubAt,
				q.Title, q.Summary, q.Brief, q.StartingInstructions,
				string(goalsJSON), string(stagesJSON), string(hintCountsJSON), string(refsJSON),
				modesToStrings(pub.ModesAvailable), nextSlugs, checksum); err != nil {
				return fmt.Errorf("insert interview_question_versions %s@%d: %w", q.Slug, q.Version, err)
			}

			factsJSON, _ := json.Marshal(q.Facts)
			constraintsJSON, _ := json.Marshal(q.Constraints)
			hintsJSON, _ := json.Marshal(q.Hints)
			rubricJSON, _ := json.Marshal(q.Rubric)
			if _, err := tx.Exec(ctx, `
				INSERT INTO interview_question_private_content (
					slug, version, facts_json, constraints_json, hints_json, rubric_json
				) VALUES ($1, $2, $3::jsonb, $4::jsonb, $5::jsonb, $6::jsonb)
			`, q.Slug, q.Version, string(factsJSON), string(constraintsJSON), string(hintsJSON), string(rubricJSON)); err != nil {
				return fmt.Errorf("insert interview_question_private_content %s@%d: %w", q.Slug, q.Version, err)
			}
		}
		return nil
	})
}

func (s *PostgresStore) IsNonAnonymousAccount(ctx context.Context, userID string) (bool, error) {
	var isAnon bool
	err := s.pool.QueryRow(ctx, `SELECT is_anonymous FROM users WHERE id = $1`, userID).Scan(&isAnon)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !isAnon, nil
}

// ListCatalogQuestions returns public question summaries, upcoming teasers, and user progress
// without ever querying interview_question_private_content.
func (s *PostgresStore) ListCatalogQuestions(ctx context.Context, ownerID string, query application.CatalogQuery, now time.Time) (application.CatalogListResult, error) {
	limit := query.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	offset, err := decodeCursor(query.Cursor)
	if err != nil {
		return application.CatalogListResult{}, err
	}

	args := []any{ownerID}
	where := []string{`q.lifecycle_status = 'published'`, `q.latest_published_version IS NOT NULL`}

	if query.Difficulty != "" {
		args = append(args, string(query.Difficulty))
		where = append(where, fmt.Sprintf("q.difficulty = $%d", len(args)))
	}
	if query.Topic != "" {
		args = append(args, string(query.Topic))
		where = append(where, fmt.Sprintf("$%d = ANY(q.topics)", len(args)))
	}
	if query.MaxMinutes > 0 {
		args = append(args, query.MaxMinutes)
		where = append(where, fmt.Sprintf("q.estimated_minutes <= $%d", len(args)))
	}
	if sTrim := strings.TrimSpace(query.Search); sTrim != "" {
		like := "%" + escapeLike(sTrim) + "%"
		args = append(args, like, sTrim)
		where = append(where, fmt.Sprintf("(q.title ILIKE $%d ESCAPE '\\' OR q.summary ILIKE $%d ESCAPE '\\' OR to_tsvector('english', q.title || ' ' || q.summary) @@ plainto_tsquery('english', $%d))", len(args)-1, len(args)-1, len(args)))
	}
	switch query.Status {
	case "not_started":
		where = append(where, `(p.status IS NULL OR p.status = 'not_started')`)
	case "in_progress":
		where = append(where, `p.status = 'in_progress'`)
	case "completed":
		where = append(where, `p.status = 'completed'`)
	case "bookmarked":
		where = append(where, `COALESCE(p.bookmarked, false) = true`)
	}

	whereSQL := strings.Join(where, " AND ")
	var total int
	countSQL := `
		SELECT COUNT(*)
		FROM interview_questions q
		LEFT JOIN interview_user_progress p
		  ON p.question_slug = q.slug AND p.owner_id = $1
		WHERE ` + whereSQL
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return application.CatalogListResult{}, err
	}

	orderSQL := `q.sort_order ASC, q.slug ASC`
	switch query.Sort {
	case "difficulty":
		orderSQL = `CASE q.difficulty WHEN 'foundations' THEN 1 WHEN 'intermediate' THEN 2 ELSE 3 END ASC, q.sort_order ASC, q.slug ASC`
	case "duration":
		orderSQL = `q.estimated_minutes ASC, q.sort_order ASC, q.slug ASC`
	case "recent":
		orderSQL = `p.last_practiced_at DESC NULLS LAST, q.sort_order ASC, q.slug ASC`
	}

	listArgs := append(append([]any(nil), args...), limit+1, offset)
	listSQL := `
		SELECT
			q.slug, q.latest_published_version, q.title, q.difficulty, q.estimated_minutes,
			q.topics, q.summary, q.lifecycle_status, q.sort_order,
			p.status, p.attempt_count, p.completed_count, p.best_score, p.best_evaluated_weight,
			p.last_attempt_id, p.last_attempt_status, p.last_stage, p.total_active_seconds,
			p.last_practiced_at, p.completed_at, COALESCE(p.bookmarked, false),
			la.id, la.question_version, la.mode, la.candidate_level, la.status, la.stage, la.report_status,
			la.paused, la.active_seconds, la.active_since, la.created_at, la.updated_at
		FROM interview_questions q
		LEFT JOIN interview_user_progress p
		  ON p.question_slug = q.slug AND p.owner_id = $1
		LEFT JOIN LATERAL (
			SELECT id, question_version, mode, candidate_level, status, stage, report_status,
			       paused, active_seconds, active_since, created_at, updated_at
			FROM interview_attempts a
			WHERE a.owner_id = $1 AND a.question_slug = q.slug AND a.expires_at > NOW()
			ORDER BY a.updated_at DESC
			LIMIT 1
		) la ON true
		WHERE ` + whereSQL + `
		ORDER BY ` + orderSQL + fmt.Sprintf(`
		LIMIT $%d OFFSET $%d`, len(listArgs)-1, len(listArgs))

	rows, err := s.pool.Query(ctx, listSQL, listArgs...)
	if err != nil {
		return application.CatalogListResult{}, err
	}
	defer rows.Close()

	items := make([]domain.PublicQuestionSummary, 0)
	for rows.Next() {
		var (
			sum            domain.PublicQuestionSummary
			topicsRaw      []string
			pStatus        *string
			pAttempts      *int
			pCompleted     *int
			pBestScore     *float64
			pBestWt        *int
			pLastAttID     *string
			pLastAttStatus *string
			pLastStage     *string
			pTotalSec      *int
			pLastPrac      *time.Time
			pCompletedAt   *time.Time
			pBookmarked    bool
			laID           *string
			laVer          *int
			laMode         *string
			laLevel        *string
			laStatus       *string
			laStage        *string
			laReportStatus *string
			laPaused       *bool
			laActiveSec    *int
			laActiveSince  *time.Time
			laCreatedAt    *time.Time
			laUpdatedAt    *time.Time
		)
		if err := rows.Scan(
			&sum.Slug, &sum.Version, &sum.Title, &sum.Difficulty, &sum.EstimatedMinutes,
			&topicsRaw, &sum.Summary, &sum.LifecycleStatus, &sum.SortOrder,
			&pStatus, &pAttempts, &pCompleted, &pBestScore, &pBestWt,
			&pLastAttID, &pLastAttStatus, &pLastStage, &pTotalSec,
			&pLastPrac, &pCompletedAt, &pBookmarked,
			&laID, &laVer, &laMode, &laLevel, &laStatus, &laStage, &laReportStatus,
			&laPaused, &laActiveSec, &laActiveSince, &laCreatedAt, &laUpdatedAt,
		); err != nil {
			return application.CatalogListResult{}, err
		}
		sum.Topics = stringsToTopics(topicsRaw)
		if pStatus != nil {
			prog := &domain.UserQuestionProgress{
				Status:          *pStatus,
				BestScore:       pBestScore,
				BestEvaluatedWt: pBestWt,
				LastPracticedAt: pLastPrac,
				CompletedAt:     pCompletedAt,
				Bookmarked:      pBookmarked,
			}
			if pAttempts != nil {
				prog.AttemptCount = *pAttempts
			}
			if pCompleted != nil {
				prog.CompletedCount = *pCompleted
			}
			if pLastAttID != nil {
				prog.LastAttemptID = *pLastAttID
			}
			if pLastAttStatus != nil {
				prog.LastAttemptStatus = *pLastAttStatus
			}
			if pLastStage != nil {
				prog.LastStage = domain.Stage(*pLastStage)
			}
			if pTotalSec != nil {
				prog.TotalActiveSeconds = *pTotalSec
			}
			sum.UserProgress = prog
		}
		if laID != nil && laVer != nil && laMode != nil && laStatus != nil && laStage != nil && laReportStatus != nil && laCreatedAt != nil && laUpdatedAt != nil {
			paused := laPaused != nil && *laPaused
			activeSec := 0
			if laActiveSec != nil {
				activeSec = *laActiveSec
			}
			candLevel := domain.LevelMid
			if laLevel != nil && *laLevel != "" {
				candLevel = domain.CandidateLevel(*laLevel)
			}
			attSum := &domain.AttemptSummary{
				ID:             *laID,
				QuestionSlug:   sum.Slug,
				QuestionTitle:  sum.Title,
				QuestionVer:    *laVer,
				Mode:           domain.Mode(*laMode),
				CandidateLevel: candLevel,
				Status:         domain.AttemptStatus(*laStatus),
				Stage:          domain.Stage(*laStage),
				ReportStatus:   domain.ReportStatus(*laReportStatus),
				Paused:         paused,
				CreatedAt:      *laCreatedAt,
				UpdatedAt:      *laUpdatedAt,
			}
			attSum.ElapsedSec = domain.ComputeElapsedSeconds(domain.Attempt{
				Status:        attSum.Status,
				Paused:        paused,
				ActiveSeconds: activeSec,
				ActiveSince:   laActiveSince,
			}, now)
			sum.LastAttemptStatus = attSum
		}
		items = append(items, sum)
	}
	if err := rows.Err(); err != nil {
		return application.CatalogListResult{}, err
	}

	hasMore := len(items) > limit
	nextCursor := ""
	if hasMore {
		items = items[:limit]
		nextCursor = encodeCursor(offset + limit)
	}

	upcoming := make([]domain.UpcomingQuestionSummary, 0)
	if query.Status == "" {
		uArgs := []any{}
		uWhere := []string{`lifecycle_status = 'upcoming'`}
		if query.Difficulty != "" {
			uArgs = append(uArgs, string(query.Difficulty))
			uWhere = append(uWhere, fmt.Sprintf("difficulty = $%d", len(uArgs)))
		}
		if query.Topic != "" {
			uArgs = append(uArgs, string(query.Topic))
			uWhere = append(uWhere, fmt.Sprintf("$%d = ANY(topics)", len(uArgs)))
		}
		if query.MaxMinutes > 0 {
			uArgs = append(uArgs, query.MaxMinutes)
			uWhere = append(uWhere, fmt.Sprintf("estimated_minutes <= $%d", len(uArgs)))
		}
		if sTrim := strings.TrimSpace(query.Search); sTrim != "" {
			like := "%" + escapeLike(sTrim) + "%"
			uArgs = append(uArgs, like, sTrim)
			uWhere = append(uWhere, fmt.Sprintf("(title ILIKE $%d ESCAPE '\\' OR summary ILIKE $%d ESCAPE '\\' OR to_tsvector('english', title || ' ' || summary) @@ plainto_tsquery('english', $%d))", len(uArgs)-1, len(uArgs)-1, len(uArgs)))
		}
		uRows, err := s.pool.Query(ctx, `
			SELECT slug, title, difficulty, estimated_minutes, topics, summary, lifecycle_status, sort_order
			FROM interview_questions
			WHERE `+strings.Join(uWhere, " AND ")+`
			ORDER BY sort_order ASC, slug ASC
			LIMIT 20
		`, uArgs...)
		if err != nil {
			return application.CatalogListResult{}, err
		}
		defer uRows.Close()
		for uRows.Next() {
			var u domain.UpcomingQuestionSummary
			var topicsRaw []string
			if err := uRows.Scan(&u.Slug, &u.Title, &u.Difficulty, &u.EstimatedMinutes, &topicsRaw, &u.Summary, &u.LifecycleStatus, &u.SortOrder); err != nil {
				return application.CatalogListResult{}, err
			}
			u.Topics = stringsToTopics(topicsRaw)
			upcoming = append(upcoming, u)
		}
		if err := uRows.Err(); err != nil {
			return application.CatalogListResult{}, err
		}
	}

	return application.CatalogListResult{
		Questions: items,
		Upcoming:  upcoming,
		Page: domain.PageInfo{
			HasMore:    hasMore,
			NextCursor: nextCursor,
			Total:      total,
		},
	}, nil
}

// GetCatalogQuestion returns ONLY public question columns and never reads interview_question_private_content.
// Explicit version lookups are permitted only if the version is published or pinned to an existing attempt owned by ownerID
// and the question is not safety_withdrawn.
func (s *PostgresStore) GetCatalogQuestion(ctx context.Context, ownerID, slug string, version int) (domain.PublicQuestion, error) {
	if !isValidSlug(slug) {
		return domain.PublicQuestion{}, domain.ErrNotFound()
	}

	var (
		q             domain.PublicQuestion
		topicsRaw     []string
		modesRaw      []string
		goalsRaw      []byte
		stagesRaw     []byte
		hintCountsRaw []byte
		refsRaw       []byte
		sqlQuery      string
		args          []any
	)
	if version <= 0 {
		sqlQuery = `
			SELECT
				q.slug, v.version, v.title, q.difficulty, q.estimated_minutes, q.topics,
				v.brief, v.starting_instructions, v.candidate_goals, v.stages_json,
				v.hint_counts_json, v.references_json, v.policy_version, v.rubric_version,
				v.modes_available, q.lifecycle_status
			FROM interview_questions q
			JOIN interview_question_versions v
			  ON v.slug = q.slug AND v.version = q.latest_published_version
			WHERE q.slug = $1
			  AND q.lifecycle_status = 'published'
			  AND q.latest_published_version IS NOT NULL
		`
		args = []any{slug}
	} else {
		sqlQuery = `
			SELECT
				q.slug, v.version, v.title, q.difficulty, q.estimated_minutes, q.topics,
				v.brief, v.starting_instructions, v.candidate_goals, v.stages_json,
				v.hint_counts_json, v.references_json, v.policy_version, v.rubric_version,
				v.modes_available, q.lifecycle_status
			FROM interview_questions q
			JOIN interview_question_versions v
			  ON v.slug = q.slug AND v.version = $2
			WHERE q.slug = $1
			  AND (
				(q.lifecycle_status = 'published' AND v.published_at IS NOT NULL)
				OR (
					q.lifecycle_status <> 'safety_withdrawn'
					AND EXISTS (
						SELECT 1
						FROM interview_attempts a
						WHERE a.owner_id = $3 AND a.question_slug = $1 AND a.question_version = $2
					)
				)
			  )
		`
		args = []any{slug, version, ownerID}
	}

	err := s.pool.QueryRow(ctx, sqlQuery, args...).Scan(
		&q.Slug, &q.Version, &q.Title, &q.Difficulty, &q.EstimatedMinutes, &topicsRaw,
		&q.Brief, &q.StartingInstructions, &goalsRaw, &stagesRaw,
		&hintCountsRaw, &refsRaw, &q.PolicyVersion, &q.RubricVersion,
		&modesRaw, &q.LifecycleStatus,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PublicQuestion{}, domain.ErrNotFound()
	}
	if err != nil {
		return domain.PublicQuestion{}, err
	}
	q.Topics = stringsToTopics(topicsRaw)
	q.ModesAvailable = stringsToModes(modesRaw)
	_ = json.Unmarshal(goalsRaw, &q.CandidateGoals)
	_ = json.Unmarshal(stagesRaw, &q.Stages)
	q.HintCounts = map[domain.Stage]int{}
	_ = json.Unmarshal(hintCountsRaw, &q.HintCounts)
	_ = json.Unmarshal(refsRaw, &q.References)
	return q, nil
}

func (s *PostgresStore) SetQuestionBookmark(ctx context.Context, ownerID, slug string, bookmarked bool, now time.Time) (domain.UserQuestionProgress, error) {
	if !isValidSlug(slug) {
		return domain.UserQuestionProgress{}, domain.ErrNotFound()
	}
	var res domain.UserQuestionProgress
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var isAnon bool
		if err := tx.QueryRow(ctx, `SELECT is_anonymous FROM users WHERE id = $1 FOR UPDATE`, ownerID).Scan(&isAnon); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return domain.ErrNotFound()
			}
			return err
		}
		if isAnon {
			return domain.ErrAccountRequired()
		}

		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM interview_questions WHERE slug = $1 AND lifecycle_status = 'published')`, slug).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return domain.ErrNotFound()
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO interview_user_progress (
				owner_id, question_slug, status, attempt_count, completed_count,
				total_active_seconds, bookmarked, updated_at
			) VALUES ($1, $2, 'not_started', 0, 0, 0, $3, $4)
			ON CONFLICT (owner_id, question_slug) DO UPDATE SET
				bookmarked = EXCLUDED.bookmarked,
				updated_at = EXCLUDED.updated_at
		`, ownerID, slug, bookmarked, now.UTC()); err != nil {
			return err
		}

		prog, err := recomputeUserProgressTx(ctx, tx, ownerID, slug, now.UTC())
		if err != nil {
			return err
		}
		res = prog
		return nil
	})
	return res, err
}

func (s *PostgresStore) GetUserProgressSummary(ctx context.Context, ownerID string) (domain.UserProgressSummary, error) {
	var sum domain.UserProgressSummary
	if err := s.pool.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE lifecycle_status = 'published'),
			COUNT(*) FILTER (WHERE lifecycle_status = 'upcoming')
		FROM interview_questions
	`).Scan(&sum.LiveCount, &sum.UpcomingCount); err != nil {
		return sum, err
	}
	if err := s.pool.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE attempt_count > 0),
			COUNT(*) FILTER (WHERE status = 'in_progress'),
			COUNT(*) FILTER (WHERE status = 'completed'),
			COALESCE(SUM(total_active_seconds), 0),
			COUNT(*) FILTER (WHERE bookmarked = true)
		FROM interview_user_progress
		WHERE owner_id = $1
	`, ownerID).Scan(
		&sum.AttemptedCount,
		&sum.ActiveCount,
		&sum.CompletedCount,
		&sum.TotalPracticeSeconds,
		&sum.BookmarkedCount,
	); err != nil {
		return sum, err
	}
	return sum, nil
}

func (s *PostgresStore) GetUserProgressDashboard(ctx context.Context, ownerID string, now time.Time) (domain.UserProgressDashboard, error) {
	summary, err := s.GetUserProgressSummary(ctx, ownerID)
	if err != nil {
		return domain.UserProgressDashboard{}, err
	}

	diffRows, err := s.pool.Query(ctx, `
		SELECT
			q.difficulty,
			COUNT(*) FILTER (WHERE p.status = 'completed'),
			COUNT(*) FILTER (WHERE p.status = 'in_progress'),
			COUNT(*)
		FROM interview_questions q
		LEFT JOIN interview_user_progress p
		  ON p.question_slug = q.slug AND p.owner_id = $1
		WHERE q.lifecycle_status = 'published'
		GROUP BY q.difficulty
		ORDER BY CASE q.difficulty WHEN 'foundations' THEN 1 WHEN 'intermediate' THEN 2 ELSE 3 END ASC
	`, ownerID)
	if err != nil {
		return domain.UserProgressDashboard{}, err
	}
	defer diffRows.Close()

	byDiff := make([]domain.DifficultyBreakdown, 0, 3)
	for diffRows.Next() {
		var b domain.DifficultyBreakdown
		if err := diffRows.Scan(&b.Difficulty, &b.Completed, &b.InProgress, &b.Total); err != nil {
			return domain.UserProgressDashboard{}, err
		}
		byDiff = append(byDiff, b)
	}
	if err := diffRows.Err(); err != nil {
		return domain.UserProgressDashboard{}, err
	}

	active, err := s.queryAttemptSummaries(ctx, ownerID, `status IN ('active', 'finalizing')`, 10, now)
	if err != nil {
		return domain.UserProgressDashboard{}, err
	}
	recent, err := s.queryAttemptSummaries(ctx, ownerID, `true`, 10, now)
	if err != nil {
		return domain.UserProgressDashboard{}, err
	}

	return domain.UserProgressDashboard{
		Summary:       summary,
		ByDifficulty:  byDiff,
		Active:        active,
		RecentUpdated: recent,
		ServerNow:     now.UTC(),
	}, nil
}

func (s *PostgresStore) queryAttemptSummaries(ctx context.Context, ownerID, filterSQL string, limit int, now time.Time) ([]domain.AttemptSummary, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.id, a.question_slug, COALESCE(q.title, a.question_slug), a.question_version,
		       a.mode, a.candidate_level, a.status, a.stage, a.report_status,
		       a.paused, a.active_seconds, a.active_since, a.created_at, a.updated_at
		FROM interview_attempts a
		LEFT JOIN interview_questions q ON q.slug = a.question_slug
		WHERE a.owner_id = $1 AND a.expires_at > $2 AND (`+filterSQL+`)
		ORDER BY a.updated_at DESC
		LIMIT $3
	`, ownerID, now.UTC(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.AttemptSummary, 0)
	for rows.Next() {
		var (
			sum         domain.AttemptSummary
			activeSec   int
			activeSince *time.Time
		)
		if err := rows.Scan(
			&sum.ID, &sum.QuestionSlug, &sum.QuestionTitle, &sum.QuestionVer,
			&sum.Mode, &sum.CandidateLevel, &sum.Status, &sum.Stage, &sum.ReportStatus,
			&sum.Paused, &activeSec, &activeSince, &sum.CreatedAt, &sum.UpdatedAt,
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

// recomputeUserProgressTx recalculates interview_user_progress atomically after any attempt lifecycle change.
// Lock order invariant: call only after locking users/interview_attempts/interview_turns.
func recomputeUserProgressTx(ctx context.Context, tx pgx.Tx, ownerID, questionSlug string, now time.Time) (domain.UserQuestionProgress, error) {
	var bookmarked bool
	err := tx.QueryRow(ctx, `
		SELECT bookmarked FROM interview_user_progress
		WHERE owner_id = $1 AND question_slug = $2
	`, ownerID, questionSlug).Scan(&bookmarked)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return domain.UserQuestionProgress{}, err
	}

	rows, err := tx.Query(ctx, `
		SELECT a.id, a.status, a.stage, a.active_seconds, a.created_at, a.updated_at, r.report_json
		FROM interview_attempts a
		LEFT JOIN interview_reports r ON r.attempt_id = a.id AND r.owner_id = a.owner_id
		WHERE a.owner_id = $1 AND a.question_slug = $2 AND a.expires_at > $3
		ORDER BY a.updated_at DESC, a.created_at DESC
	`, ownerID, questionSlug, now.UTC())
	if err != nil {
		return domain.UserQuestionProgress{}, err
	}
	defer rows.Close()

	var (
		attemptCount   int
		completedCount int
		totalActiveSec int
		bestScore      *float64
		bestWeight     *int
		lastID         *string
		lastStatus     *string
		lastStage      *string
		firstStarted   *time.Time
		lastPracticed  *time.Time
		completedAt    *time.Time
	)
	for rows.Next() {
		var (
			id        string
			status    string
			stage     string
			activeSec int
			createdAt time.Time
			updatedAt time.Time
			repRaw    []byte
		)
		if err := rows.Scan(&id, &status, &stage, &activeSec, &createdAt, &updatedAt, &repRaw); err != nil {
			return domain.UserQuestionProgress{}, err
		}
		attemptCount++
		if activeSec > 0 {
			totalActiveSec += activeSec
		}
		if lastID == nil {
			idCopy := id
			stCopy := status
			sgCopy := stage
			lastID = &idCopy
			lastStatus = &stCopy
			lastStage = &sgCopy
		}
		if firstStarted == nil || createdAt.Before(*firstStarted) {
			t := createdAt
			firstStarted = &t
		}
		if lastPracticed == nil || updatedAt.After(*lastPracticed) {
			t := updatedAt
			lastPracticed = &t
		}
		if status == string(domain.StatusCompleted) {
			completedCount++
			if completedAt == nil || updatedAt.Before(*completedAt) {
				t := updatedAt
				completedAt = &t
			}
			if len(repRaw) > 0 {
				var rep struct {
					AggregateScore  *float64 `json:"aggregateScore"`
					EvaluatedWeight int      `json:"evaluatedWeight"`
				}
				if json.Unmarshal(repRaw, &rep) == nil && rep.AggregateScore != nil {
					if bestScore == nil || *rep.AggregateScore > *bestScore || (*rep.AggregateScore == *bestScore && (bestWeight == nil || rep.EvaluatedWeight > *bestWeight)) {
						sc := *rep.AggregateScore
						wt := rep.EvaluatedWeight
						bestScore = &sc
						bestWeight = &wt
					}
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return domain.UserQuestionProgress{}, err
	}

	if attemptCount == 0 && !bookmarked {
		_, err = tx.Exec(ctx, `DELETE FROM interview_user_progress WHERE owner_id = $1 AND question_slug = $2`, ownerID, questionSlug)
		return domain.UserQuestionProgress{Status: "not_started", Bookmarked: false}, err
	}

	progStatus := "not_started"
	if completedCount > 0 {
		progStatus = "completed"
	} else if attemptCount > 0 {
		progStatus = "in_progress"
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO interview_user_progress (
			owner_id, question_slug, status, attempt_count, completed_count,
			best_score, best_evaluated_weight, last_attempt_id, last_attempt_status, last_stage,
			total_active_seconds, first_started_at, last_practiced_at, completed_at, bookmarked, updated_at
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9, $10,
			$11, $12, $13, $14, $15, $16
		)
		ON CONFLICT (owner_id, question_slug) DO UPDATE SET
			status = EXCLUDED.status,
			attempt_count = EXCLUDED.attempt_count,
			completed_count = EXCLUDED.completed_count,
			best_score = EXCLUDED.best_score,
			best_evaluated_weight = EXCLUDED.best_evaluated_weight,
			last_attempt_id = EXCLUDED.last_attempt_id,
			last_attempt_status = EXCLUDED.last_attempt_status,
			last_stage = EXCLUDED.last_stage,
			total_active_seconds = EXCLUDED.total_active_seconds,
			first_started_at = EXCLUDED.first_started_at,
			last_practiced_at = EXCLUDED.last_practiced_at,
			completed_at = EXCLUDED.completed_at,
			bookmarked = EXCLUDED.bookmarked,
			updated_at = EXCLUDED.updated_at
	`, ownerID, questionSlug, progStatus, attemptCount, completedCount,
		bestScore, bestWeight, lastID, lastStatus, lastStage,
		totalActiveSec, firstStarted, lastPracticed, completedAt, bookmarked, now.UTC()); err != nil {
		return domain.UserQuestionProgress{}, err
	}

	out := domain.UserQuestionProgress{
		Status:             progStatus,
		AttemptCount:       attemptCount,
		CompletedCount:     completedCount,
		BestScore:          bestScore,
		BestEvaluatedWt:    bestWeight,
		TotalActiveSeconds: totalActiveSec,
		LastPracticedAt:    lastPracticed,
		CompletedAt:        completedAt,
		Bookmarked:         bookmarked,
	}
	if lastID != nil {
		out.LastAttemptID = *lastID
	}
	if lastStatus != nil {
		out.LastAttemptStatus = *lastStatus
	}
	if lastStage != nil {
		out.LastStage = domain.Stage(*lastStage)
	}
	return out, nil
}

// SweepExpiredLeases transitions abandoned pending turns to failed and releases AI admissions without charging credits.
func (s *PostgresStore) SweepExpiredLeases(ctx context.Context, now time.Time, batchLimit int) (int64, error) {
	if batchLimit <= 0 || batchLimit > 500 {
		batchLimit = 100
	}
	var swept int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, attempt_id, owner_id, request_id, turn_type
			FROM interview_turns
			WHERE status = 'pending' AND lease_expires_at IS NOT NULL AND lease_expires_at <= $1
			ORDER BY lease_expires_at ASC
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		`, now.UTC(), batchLimit)
		if err != nil {
			return err
		}
		type expiredRow struct {
			id, attemptID, ownerID, requestID, turnType string
		}
		var expired []expiredRow
		for rows.Next() {
			var r expiredRow
			if err := rows.Scan(&r.id, &r.attemptID, &r.ownerID, &r.requestID, &r.turnType); err != nil {
				rows.Close()
				return err
			}
			expired = append(expired, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		for _, r := range expired {
			if err := s.aiStore.FailInTx(ctx, tx, r.ownerID, r.requestID, "INTERVIEW_LEASE_EXPIRED", now.UTC()); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE interview_turns
				SET status = 'failed', error_code = 'INTERVIEW_LEASE_EXPIRED', lease_expires_at = NULL, lease_id = NULL, updated_at = $2
				WHERE id = $1 AND owner_id = $3
			`, r.id, now.UTC(), r.ownerID); err != nil {
				return err
			}
			if r.turnType == string(domain.TurnDebrief) {
				if _, err := tx.Exec(ctx, `
					UPDATE interview_attempts
					SET report_status = 'failed', updated_at = $2
					WHERE id = $1 AND owner_id = $3 AND status = 'finalizing' AND report_status = 'pending'
				`, r.attemptID, now.UTC(), r.ownerID); err != nil {
					return err
				}
			}
			swept++
		}
		return nil
	})
	return swept, err
}
