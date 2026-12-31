CREATE TABLE IF NOT EXISTS interview_level_policies (
    level                   VARCHAR(16) PRIMARY KEY CHECK (level IN ('junior', 'mid', 'senior')),
    sort_order              INT NOT NULL,
    label                   VARCHAR(64) NOT NULL,
    experience_range        VARCHAR(32) NOT NULL,
    description             TEXT NOT NULL,
    pacing_summary          VARCHAR(128) NOT NULL,
    expectations_json       JSONB NOT NULL,
    stage_policies_json     JSONB NOT NULL,
    rubric_multipliers_json JSONB NOT NULL,
    auto_hint_on_miss       BOOLEAN NOT NULL DEFAULT false,
    auto_hint_on_constraint BOOLEAN NOT NULL DEFAULT false,
    constraint_framing      TEXT NOT NULL DEFAULT '',
    content_checksum        CHAR(64) NOT NULL,
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS interview_stage_criteria (
    question_slug       VARCHAR(80) NOT NULL REFERENCES interview_questions(slug) ON DELETE CASCADE,
    stage               VARCHAR(32) NOT NULL,
    criterion_id        VARCHAR(64) NOT NULL,
    sort_order          INT NOT NULL,
    min_level           VARCHAR(16) NOT NULL CHECK (min_level IN ('junior', 'mid', 'senior')),
    criterion_text      TEXT NOT NULL,
    rubric_dimension_id VARCHAR(64) NOT NULL DEFAULT '',
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (question_slug, stage, criterion_id)
);

CREATE INDEX IF NOT EXISTS idx_interview_stage_criteria_lookup
    ON interview_stage_criteria (question_slug, stage, sort_order);

ALTER TABLE interview_attempts
    ADD COLUMN IF NOT EXISTS stage_coverage JSONB NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE interview_turns
    ADD COLUMN IF NOT EXISTS stage VARCHAR(32);

CREATE INDEX IF NOT EXISTS idx_interview_turns_attempt_stage_type
    ON interview_turns (attempt_id, stage, turn_type, status);
