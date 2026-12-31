DROP TABLE IF EXISTS interview_reports;
DROP TABLE IF EXISTS interview_turns;
DROP TABLE IF EXISTS interview_checkpoints;
DROP TABLE IF EXISTS interview_boards;
DROP TABLE IF EXISTS interview_attempts;

DELETE FROM ai_generation_requests WHERE mode = 'interview';

ALTER TABLE ai_generation_requests
    DROP CONSTRAINT IF EXISTS ai_generation_requests_mode_check;

ALTER TABLE ai_generation_requests
    ADD CONSTRAINT ai_generation_requests_mode_check
    CHECK (mode IN ('diagram', 'sketch', 'node_docs', 'nib'));
