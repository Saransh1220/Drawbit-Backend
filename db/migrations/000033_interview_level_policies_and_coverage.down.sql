DROP INDEX IF EXISTS idx_interview_turns_attempt_stage_type;

ALTER TABLE interview_turns
    DROP COLUMN IF EXISTS stage;

ALTER TABLE interview_attempts
    DROP COLUMN IF EXISTS stage_coverage;

DROP INDEX IF EXISTS idx_interview_stage_criteria_lookup;

DROP TABLE IF EXISTS interview_stage_criteria;

DROP TABLE IF EXISTS interview_level_policies;
