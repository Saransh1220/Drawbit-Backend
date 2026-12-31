package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/drawbit/backend/internal/modules/interview/domain"
	"github.com/jackc/pgx/v5"
)

// SeedPolicies idempotently upserts configurable level policies and structured stage criteria into PostgreSQL.
func (s *PostgresStore) SeedPolicies(
	ctx context.Context,
	levels []domain.LevelPolicy,
	criteria map[string]map[domain.Stage][]domain.StageCriterion,
	now time.Time,
) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		ts := now.UTC()
		for _, lp := range levels {
			expJSON, _ := json.Marshal(lp.Expectations)
			stageJSON, _ := json.Marshal(lp.StagePolicies)
			multJSON, _ := json.Marshal(lp.RubricMultipliers)
			checksum := lp.Checksum()
			if _, err := tx.Exec(ctx, `
				INSERT INTO interview_level_policies (
					level, sort_order, label, experience_range, description, pacing_summary,
					expectations_json, stage_policies_json, rubric_multipliers_json,
					auto_hint_on_miss, auto_hint_on_constraint, constraint_framing,
					content_checksum, updated_at
				) VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9::jsonb, $10, $11, $12, $13, $14)
				ON CONFLICT (level) DO UPDATE SET
					sort_order = EXCLUDED.sort_order,
					label = EXCLUDED.label,
					experience_range = EXCLUDED.experience_range,
					description = EXCLUDED.description,
					pacing_summary = EXCLUDED.pacing_summary,
					expectations_json = EXCLUDED.expectations_json,
					stage_policies_json = EXCLUDED.stage_policies_json,
					rubric_multipliers_json = EXCLUDED.rubric_multipliers_json,
					auto_hint_on_miss = EXCLUDED.auto_hint_on_miss,
					auto_hint_on_constraint = EXCLUDED.auto_hint_on_constraint,
					constraint_framing = EXCLUDED.constraint_framing,
					content_checksum = EXCLUDED.content_checksum,
					updated_at = EXCLUDED.updated_at
				WHERE interview_level_policies.content_checksum <> EXCLUDED.content_checksum
			`, string(lp.Level), lp.SortOrder, lp.Label, lp.ExperienceRange, lp.Description, lp.PacingSummary,
				string(expJSON), string(stageJSON), string(multJSON),
				lp.AutoHintOnMiss, lp.AutoHintOnConstraint, lp.ConstraintFraming,
				checksum, ts); err != nil {
				return fmt.Errorf("upsert interview_level_policies %s: %w", lp.Level, err)
			}
		}

		for slug, byStage := range criteria {
			for stage, items := range byStage {
				for _, it := range items {
					if _, err := tx.Exec(ctx, `
						INSERT INTO interview_stage_criteria (
							question_slug, stage, criterion_id, sort_order, min_level, criterion_text, rubric_dimension_id, updated_at
						) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
						ON CONFLICT (question_slug, stage, criterion_id) DO UPDATE SET
							sort_order = EXCLUDED.sort_order,
							min_level = EXCLUDED.min_level,
							criterion_text = EXCLUDED.criterion_text,
							rubric_dimension_id = EXCLUDED.rubric_dimension_id,
							updated_at = EXCLUDED.updated_at
					`, slug, string(stage), it.ID, it.SortOrder, string(it.MinLevel), it.Text, it.RubricDimensionID, ts); err != nil {
						return fmt.Errorf("upsert interview_stage_criteria %s.%s.%s: %w", slug, stage, it.ID, err)
					}
				}
			}
		}
		return nil
	})
}

func (s *PostgresStore) ListLevelPolicies(ctx context.Context) ([]domain.LevelPolicy, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT level, sort_order, label, experience_range, description, pacing_summary,
		       expectations_json, stage_policies_json, rubric_multipliers_json,
		       auto_hint_on_miss, auto_hint_on_constraint, constraint_framing
		FROM interview_level_policies
		ORDER BY sort_order ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.LevelPolicy, 0, 3)
	for rows.Next() {
		var (
			lp       domain.LevelPolicy
			expRaw   []byte
			stageRaw []byte
			multRaw  []byte
		)
		if err := rows.Scan(
			&lp.Level, &lp.SortOrder, &lp.Label, &lp.ExperienceRange, &lp.Description, &lp.PacingSummary,
			&expRaw, &stageRaw, &multRaw,
			&lp.AutoHintOnMiss, &lp.AutoHintOnConstraint, &lp.ConstraintFraming,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(expRaw, &lp.Expectations)
		_ = json.Unmarshal(stageRaw, &lp.StagePolicies)
		_ = json.Unmarshal(multRaw, &lp.RubricMultipliers)
		out = append(out, lp)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListStageCriteria(ctx context.Context, questionSlug string) (map[domain.Stage][]domain.StageCriterion, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT stage, criterion_id, sort_order, min_level, criterion_text, rubric_dimension_id
		FROM interview_stage_criteria
		WHERE question_slug = $1
		ORDER BY stage ASC, sort_order ASC
	`, questionSlug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[domain.Stage][]domain.StageCriterion)
	for rows.Next() {
		var (
			stage domain.Stage
			it    domain.StageCriterion
		)
		if err := rows.Scan(&stage, &it.ID, &it.SortOrder, &it.MinLevel, &it.Text, &it.RubricDimensionID); err != nil {
			return nil, err
		}
		out[stage] = append(out[stage], it)
	}
	return out, rows.Err()
}
