ALTER TABLE ai_generation_requests
    DROP CONSTRAINT IF EXISTS ai_generation_requests_mode_check;

ALTER TABLE ai_generation_requests
    ADD CONSTRAINT ai_generation_requests_mode_check
    CHECK (mode IN ('diagram', 'sketch', 'node_docs', 'nib'));
