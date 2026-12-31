CREATE TABLE interview_questions (
    slug VARCHAR(80) PRIMARY KEY CHECK (
        slug ~ '^[a-z0-9]+(?:-[a-z0-9]+)*$'
        AND length(slug) BETWEEN 2 AND 80
    ),
    lifecycle_status VARCHAR(24) NOT NULL DEFAULT 'draft' CHECK (
        lifecycle_status IN ('draft', 'upcoming', 'published', 'withdrawn', 'safety_withdrawn')
    ),
    sort_order INT NOT NULL DEFAULT 100,
    latest_published_version INT CHECK (latest_published_version IS NULL OR latest_published_version >= 1),
    category_group VARCHAR(32) NOT NULL DEFAULT 'hld',
    title VARCHAR(160) NOT NULL CHECK (length(btrim(title)) > 0),
    summary TEXT NOT NULL CHECK (length(btrim(summary)) > 0),
    difficulty VARCHAR(24) NOT NULL CHECK (difficulty IN ('foundations', 'intermediate', 'advanced')),
    estimated_minutes INT NOT NULL CHECK (estimated_minutes BETWEEN 10 AND 120),
    topics TEXT[] NOT NULL CHECK (cardinality(topics) >= 1),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_interview_questions_status_order
    ON interview_questions (lifecycle_status, sort_order ASC, slug ASC);

CREATE INDEX idx_interview_questions_topics
    ON interview_questions USING GIN (topics);

CREATE INDEX idx_interview_questions_search
    ON interview_questions USING GIN (to_tsvector('english', title || ' ' || summary));

CREATE TABLE interview_question_versions (
    slug VARCHAR(80) NOT NULL REFERENCES interview_questions(slug) ON DELETE RESTRICT,
    version INT NOT NULL CHECK (version >= 1),
    policy_version INT NOT NULL CHECK (policy_version >= 1),
    rubric_version INT NOT NULL CHECK (rubric_version >= 1),
    published_at TIMESTAMPTZ,
    title VARCHAR(160) NOT NULL CHECK (length(btrim(title)) > 0),
    summary TEXT NOT NULL CHECK (length(btrim(summary)) > 0),
    brief TEXT NOT NULL CHECK (length(btrim(brief)) > 0),
    starting_instructions TEXT NOT NULL DEFAULT '',
    candidate_goals JSONB NOT NULL,
    stages_json JSONB NOT NULL,
    hint_counts_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    references_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    modes_available TEXT[] NOT NULL DEFAULT '{guided}',
    next_practice_slugs TEXT[] NOT NULL DEFAULT '{}',
    content_checksum CHAR(64) NOT NULL CHECK (content_checksum ~ '^[0-9a-f]{64}$'),
    PRIMARY KEY (slug, version)
);

CREATE TABLE interview_question_private_content (
    slug VARCHAR(80) NOT NULL,
    version INT NOT NULL,
    facts_json JSONB NOT NULL,
    constraints_json JSONB NOT NULL,
    hints_json JSONB NOT NULL,
    rubric_json JSONB NOT NULL,
    PRIMARY KEY (slug, version),
    FOREIGN KEY (slug, version) REFERENCES interview_question_versions(slug, version) ON DELETE RESTRICT
);

ALTER TABLE interview_attempts
    ADD COLUMN last_heartbeat_at TIMESTAMPTZ,
    ADD COLUMN active_segment_max_seconds INT NOT NULL DEFAULT 14400 CHECK (active_segment_max_seconds >= 60),
    ADD COLUMN timer_mode VARCHAR(16) NOT NULL DEFAULT 'stopwatch' CHECK (timer_mode IN ('stopwatch', 'countdown')),
    ADD COLUMN completed_stages TEXT[] NOT NULL DEFAULT '{}';

CREATE INDEX idx_interview_attempts_active_owner_question
    ON interview_attempts (owner_id, question_slug)
    WHERE status = 'active';

CREATE TABLE interview_user_progress (
    owner_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    question_slug VARCHAR(80) NOT NULL REFERENCES interview_questions(slug) ON DELETE RESTRICT,
    status VARCHAR(24) NOT NULL CHECK (status IN ('not_started', 'in_progress', 'completed')),
    attempt_count INT NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    completed_count INT NOT NULL DEFAULT 0 CHECK (completed_count >= 0),
    best_score NUMERIC(4,2) CHECK (best_score IS NULL OR (best_score >= 1 AND best_score <= 4)),
    best_evaluated_weight INT CHECK (best_evaluated_weight IS NULL OR (best_evaluated_weight BETWEEN 0 AND 100)),
    last_attempt_id UUID REFERENCES interview_attempts(id) ON DELETE SET NULL,
    last_attempt_status VARCHAR(24),
    last_stage VARCHAR(32),
    total_active_seconds INT NOT NULL DEFAULT 0 CHECK (total_active_seconds >= 0),
    first_started_at TIMESTAMPTZ,
    last_practiced_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    bookmarked BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (owner_id, question_slug)
);

CREATE INDEX idx_interview_user_progress_owner_recent
    ON interview_user_progress (owner_id, last_practiced_at DESC NULLS LAST);
