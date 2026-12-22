CREATE TABLE ai_generation_requests (
    user_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    request_id UUID NOT NULL,
    mode VARCHAR(24) NOT NULL CHECK (mode IN ('diagram', 'sketch', 'node_docs')),
    input_fingerprint BYTEA NOT NULL CHECK (octet_length(input_fingerprint) = 32),
    state VARCHAR(24) NOT NULL CHECK (state IN ('pending', 'completed', 'failed')),
    admission_month VARCHAR(7) NOT NULL,
    lease_expires_at TIMESTAMPTZ NOT NULL,
    payload_key_id VARCHAR(64),
    payload_encrypted TEXT,
    payload_expires_at TIMESTAMPTZ,
    error_code VARCHAR(64),
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, request_id)
);

CREATE INDEX idx_ai_requests_user_state_lease
    ON ai_generation_requests (user_id, state, lease_expires_at);

CREATE INDEX idx_ai_requests_payload_expires
    ON ai_generation_requests (payload_expires_at)
    WHERE payload_encrypted IS NOT NULL;

CREATE INDEX idx_ai_requests_expires
    ON ai_generation_requests (expires_at);
