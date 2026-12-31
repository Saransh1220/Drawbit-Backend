ALTER TABLE interview_attempts
    ADD COLUMN candidate_level VARCHAR(16) NOT NULL DEFAULT 'mid'
    CHECK (candidate_level IN ('junior', 'mid', 'senior'));
