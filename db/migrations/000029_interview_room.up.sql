ALTER TABLE ai_generation_requests
    DROP CONSTRAINT IF EXISTS ai_generation_requests_mode_check;

ALTER TABLE ai_generation_requests
    ADD CONSTRAINT ai_generation_requests_mode_check
    CHECK (mode IN ('diagram', 'sketch', 'node_docs', 'nib', 'interview'));

CREATE TABLE interview_attempts (
    id UUID PRIMARY KEY,
    owner_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    client_start_id UUID NOT NULL,
    mode VARCHAR(16) NOT NULL CHECK (mode IN ('guided', 'mock')),
    question_slug VARCHAR(80) NOT NULL,
    question_version INT NOT NULL CHECK (question_version >= 1),
    policy_version INT NOT NULL CHECK (policy_version >= 1),
    rubric_version INT NOT NULL CHECK (rubric_version >= 1),
    status VARCHAR(24) NOT NULL CHECK (status IN ('active', 'finalizing', 'completed')),
    stage VARCHAR(32) NOT NULL CHECK (stage IN ('brief_clarify', 'interfaces_data', 'high_level_design', 'deep_dive', 'wrap_debrief')),
    skipped_stages TEXT[] NOT NULL DEFAULT '{}',
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision >= 1),
    active_seconds INT NOT NULL DEFAULT 0 CHECK (active_seconds >= 0),
    active_since TIMESTAMPTZ,
    paused BOOLEAN NOT NULL DEFAULT FALSE,
    deadline_at TIMESTAMPTZ,
    constraint_id VARCHAR(80) NOT NULL DEFAULT '',
    constraint_revealed_at TIMESTAMPTZ,
    constraint_acknowledged_at TIMESTAMPTZ,
    shown_hints JSONB NOT NULL DEFAULT '{}'::jsonb,
    latest_turn_seq INT NOT NULL DEFAULT 0 CHECK (latest_turn_seq >= 0),
    board_revision BIGINT NOT NULL DEFAULT 0 CHECK (board_revision >= 0),
    report_status VARCHAR(24) NOT NULL DEFAULT 'none' CHECK (report_status IN ('none', 'pending', 'ready', 'failed')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,
    UNIQUE (owner_id, client_start_id)
);

CREATE INDEX idx_interview_attempts_owner_updated
    ON interview_attempts (owner_id, updated_at DESC);

CREATE INDEX idx_interview_attempts_owner_status
    ON interview_attempts (owner_id, status);

CREATE INDEX idx_interview_attempts_expires
    ON interview_attempts (expires_at);

CREATE TABLE interview_boards (
    attempt_id UUID PRIMARY KEY REFERENCES interview_attempts(id) ON DELETE CASCADE,
    owner_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    schema_version INT NOT NULL DEFAULT 1 CHECK (schema_version = 1),
    board_revision BIGINT NOT NULL DEFAULT 0 CHECK (board_revision >= 0),
    scene_json JSONB NOT NULL,
    element_count INT NOT NULL DEFAULT 0 CHECK (element_count >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE interview_checkpoints (
    id UUID PRIMARY KEY,
    attempt_id UUID NOT NULL REFERENCES interview_attempts(id) ON DELETE CASCADE,
    owner_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    stage VARCHAR(32) NOT NULL CHECK (stage IN ('brief_clarify', 'interfaces_data', 'high_level_design', 'deep_dive', 'wrap_debrief')),
    stage_revision INT NOT NULL CHECK (stage_revision >= 1),
    skipped BOOLEAN NOT NULL DEFAULT FALSE,
    board_revision BIGINT NOT NULL CHECK (board_revision >= 0),
    summary_text TEXT NOT NULL DEFAULT '',
    graph_json JSONB NOT NULL,
    scene_json JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (attempt_id, stage, stage_revision)
);

CREATE INDEX idx_interview_checkpoints_attempt_created
    ON interview_checkpoints (attempt_id, created_at ASC);

CREATE TABLE interview_turns (
    id UUID PRIMARY KEY,
    attempt_id UUID NOT NULL REFERENCES interview_attempts(id) ON DELETE CASCADE,
    owner_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    request_id UUID NOT NULL,
    turn_seq INT,
    turn_type VARCHAR(32) NOT NULL CHECK (turn_type IN ('clarification', 'checkpoint', 'follow_up', 'debrief', 'system_constraint')),
    payload_fingerprint BYTEA NOT NULL CHECK (octet_length(payload_fingerprint) = 32),
    attempt_revision BIGINT NOT NULL CHECK (attempt_revision >= 1),
    board_revision BIGINT NOT NULL CHECK (board_revision >= 0),
    checkpoint_id UUID REFERENCES interview_checkpoints(id) ON DELETE SET NULL,
    input_text TEXT NOT NULL DEFAULT '',
    status VARCHAR(24) NOT NULL CHECK (status IN ('pending', 'completed', 'failed')),
    lease_expires_at TIMESTAMPTZ,
    output_json JSONB,
    error_code VARCHAR(64),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (attempt_id, request_id)
);

CREATE UNIQUE INDEX idx_interview_turns_one_pending_per_attempt
    ON interview_turns (attempt_id)
    WHERE status = 'pending';

CREATE INDEX idx_interview_turns_attempt_seq
    ON interview_turns (attempt_id, turn_seq ASC NULLS LAST, created_at ASC);

CREATE TABLE interview_reports (
    attempt_id UUID PRIMARY KEY REFERENCES interview_attempts(id) ON DELETE CASCADE,
    owner_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    question_slug VARCHAR(80) NOT NULL,
    question_version INT NOT NULL CHECK (question_version >= 1),
    rubric_version INT NOT NULL CHECK (rubric_version >= 1),
    request_id UUID NOT NULL,
    input_checkpoint_ids UUID[] NOT NULL DEFAULT '{}',
    report_json JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
