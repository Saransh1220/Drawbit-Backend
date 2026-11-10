-- Extension for UUID generation
CREATE EXTENSION IF NOT EXISTS "uuid-ossp";

-- ============================================================================
-- 1. USERS TABLE
-- ============================================================================
CREATE TABLE users (
    id VARCHAR(64) PRIMARY KEY,
    email VARCHAR(255) UNIQUE,
    display_name VARCHAR(255),
    avatar_url TEXT,
    is_anonymous BOOLEAN NOT NULL DEFAULT FALSE,
    is_admin BOOLEAN NOT NULL DEFAULT FALSE,
    subscription_tier VARCHAR(32) NOT NULL DEFAULT 'Free', -- 'Free', 'Plus', 'Team'
    subscription_status VARCHAR(32) NOT NULL DEFAULT 'inactive', -- 'inactive', 'active', 'trialing', 'past_due', 'canceled', 'on_hold'
    dodo_customer_id VARCHAR(128),
    dodo_subscription_id VARCHAR(128),
    dodo_product_id VARCHAR(128),
    dodo_checkout_session_id VARCHAR(128),
    cancel_at_period_end BOOLEAN NOT NULL DEFAULT FALSE,
    current_period_end TIMESTAMPTZ,
    ai_credits_remaining INT NOT NULL DEFAULT 0,
    ai_credits_limit INT NOT NULL DEFAULT 0,
    ai_credits_reset_month VARCHAR(7), -- 'YYYY-MM'
    ai_credits_updated_at TIMESTAMPTZ,
    ai_last_used_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_users_email ON users (email);
CREATE INDEX idx_users_dodo_customer_id ON users (dodo_customer_id);

-- ============================================================================
-- 2. REFRESH TOKENS (For secure JWT session rotation)
-- ============================================================================
CREATE TABLE auth_refresh_tokens (
    id VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash VARCHAR(128) NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_refresh_tokens_user ON auth_refresh_tokens (user_id);

-- ============================================================================
-- 3. WORKSPACES TABLE
-- ============================================================================
CREATE TABLE workspaces (
    id VARCHAR(64) PRIMARY KEY,
    name VARCHAR(100) NOT NULL,
    owner_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    description TEXT,
    color VARCHAR(40) DEFAULT '#2563eb',
    member_count INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_workspaces_owner ON workspaces (owner_id);

-- ============================================================================
-- 4. WORKSPACE MEMBERS TABLE
-- ============================================================================
CREATE TABLE workspace_members (
    workspace_id VARCHAR(64) NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role VARCHAR(32) NOT NULL DEFAULT 'member', -- 'owner', 'admin', 'member'
    status VARCHAR(32) NOT NULL DEFAULT 'active', -- 'active', 'suspended'
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (workspace_id, user_id)
);

CREATE INDEX idx_workspace_members_user ON workspace_members (user_id);

-- ============================================================================
-- 5. WORKSPACE INVITES TABLE
-- ============================================================================
CREATE TABLE workspace_invites (
    id VARCHAR(64) PRIMARY KEY,
    workspace_id VARCHAR(64) NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    email VARCHAR(255) NOT NULL,
    email_normalized VARCHAR(255) NOT NULL,
    role VARCHAR(32) NOT NULL DEFAULT 'member',
    status VARCHAR(32) NOT NULL DEFAULT 'pending', -- 'pending', 'accepted', 'declined', 'revoked'
    invited_by VARCHAR(64) NOT NULL REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_workspace_invites_email ON workspace_invites (email_normalized);
CREATE INDEX idx_workspace_invites_status ON workspace_invites (workspace_id, status);

-- ============================================================================
-- 6. FOLDERS TABLE
-- ============================================================================
CREATE TABLE folders (
    id VARCHAR(64) PRIMARY KEY,
    workspace_id VARCHAR(64) NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name VARCHAR(100) NOT NULL,
    visibility VARCHAR(32) NOT NULL DEFAULT 'public', -- 'public', 'private'
    color VARCHAR(40),
    created_by VARCHAR(64) NOT NULL REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_folders_workspace ON folders (workspace_id);

-- ============================================================================
-- 7. WORKSPACE ACTIVITY TABLE
-- ============================================================================
CREATE TABLE workspace_activities (
    id VARCHAR(64) PRIMARY KEY,
    workspace_id VARCHAR(64) NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    type VARCHAR(64) NOT NULL, -- 'member_joined', 'canvas_created', etc.
    actor_id VARCHAR(64) NOT NULL REFERENCES users(id),
    actor_name VARCHAR(255) NOT NULL,
    target_id VARCHAR(64) NOT NULL,
    target_name VARCHAR(255) NOT NULL,
    target_type VARCHAR(64) NOT NULL, -- 'canvas', 'folder', 'workspace'
    drawing_id VARCHAR(64),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_activities_workspace_date ON workspace_activities (workspace_id, created_at DESC);

-- ============================================================================
-- 8. DRAWINGS TABLE
-- ============================================================================
CREATE TABLE drawings (
    id VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    title VARCHAR(100) NOT NULL DEFAULT 'Untitled scene',
    elements_encrypted TEXT, -- AES-256-GCM base64 ciphertext
    elements_iv VARCHAR(120), -- base64 IV
    elements_tag VARCHAR(120), -- base64 Auth Tag
    encryption_mode VARCHAR(32) NOT NULL DEFAULT 'rest', -- 'rest', 'share'
    e2ee_version INT NOT NULL DEFAULT 2, -- 1: Client E2EE, 2: Server At-Rest
    e2ee_alg VARCHAR(64) NOT NULL DEFAULT 'AES-256-GCM-REST',
    collab_open BOOLEAN NOT NULL DEFAULT FALSE,
    studio_id VARCHAR(120),
    workspace_id VARCHAR(64) REFERENCES workspaces(id) ON DELETE SET NULL,
    folder_id VARCHAR(64) REFERENCES folders(id) ON DELETE SET NULL,
    visibility VARCHAR(32) NOT NULL DEFAULT 'private', -- 'public', 'private'
    folder_visibility VARCHAR(32) NOT NULL DEFAULT 'private',
    created_by VARCHAR(64) NOT NULL REFERENCES users(id),
    created_by_name VARCHAR(255),
    updated_by VARCHAR(64) NOT NULL,
    updated_by_name VARCHAR(255),
    private_member_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    collaborator_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    favorite_user_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_drawings_user ON drawings (user_id);
CREATE INDEX idx_drawings_workspace ON drawings (workspace_id);
CREATE INDEX idx_drawings_folder ON drawings (folder_id);
CREATE INDEX idx_drawings_updated ON drawings (updated_at DESC);

-- ============================================================================
-- 9. DRAWING VERSIONS TABLE
-- ============================================================================
CREATE TABLE drawing_versions (
    id VARCHAR(64) PRIMARY KEY,
    drawing_id VARCHAR(64) NOT NULL REFERENCES drawings(id) ON DELETE CASCADE,
    title VARCHAR(100) NOT NULL,
    elements_encrypted TEXT,
    elements_iv VARCHAR(120),
    elements_tag VARCHAR(120),
    payload_mode VARCHAR(32) NOT NULL DEFAULT 'rest', -- 'rest', 'share', 'metadata'
    reason VARCHAR(32) NOT NULL DEFAULT 'autosave', -- 'autosave', 'create', 'rename', 'delete', 'restore'
    actor_id VARCHAR(64) NOT NULL REFERENCES users(id),
    actor_name VARCHAR(255) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_drawing_versions_drawing ON drawing_versions (drawing_id, created_at DESC);

-- ============================================================================
-- 10. DRAWING NOTES TABLE
-- ============================================================================
CREATE TABLE drawing_notes (
    id VARCHAR(64) PRIMARY KEY,
    drawing_id VARCHAR(64) NOT NULL REFERENCES drawings(id) ON DELETE CASCADE,
    title VARCHAR(255),
    text TEXT NOT NULL DEFAULT '',
    on_canvas BOOLEAN NOT NULL DEFAULT FALSE,
    note_kind VARCHAR(32) NOT NULL DEFAULT 'note', -- 'note', 'code'
    is_code_link BOOLEAN NOT NULL DEFAULT FALSE,
    source_note_id VARCHAR(64),
    source_block_id VARCHAR(64),
    code_language VARCHAR(64),
    block_title VARCHAR(255),
    created_by VARCHAR(64) NOT NULL REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_drawing_notes_drawing ON drawing_notes (drawing_id);

-- ============================================================================
-- 11. FEEDBACK SUBMISSIONS TABLE
-- ============================================================================
CREATE TABLE feedback_submissions (
    id VARCHAR(64) PRIMARY KEY,
    type VARCHAR(32) NOT NULL, -- 'bug', 'feature', 'general'
    status VARCHAR(32) NOT NULL DEFAULT 'new', -- 'new', 'reviewing', 'planned', 'closed'
    title VARCHAR(200) NOT NULL,
    description TEXT NOT NULL,
    reporter_name VARCHAR(200) NOT NULL,
    reporter_email VARCHAR(200) NOT NULL,
    user_id VARCHAR(64) REFERENCES users(id) ON DELETE SET NULL,
    is_anonymous BOOLEAN NOT NULL DEFAULT FALSE,
    user_display_name VARCHAR(200),
    user_auth_email VARCHAR(200),
    drawing_id VARCHAR(64),
    drawing_title VARCHAR(200),
    workspace_id VARCHAR(64),
    workspace_name VARCHAR(200),
    context JSONB NOT NULL,
    screenshot JSONB, -- { name, path, downloadURL, contentType, size }
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_feedback_status ON feedback_submissions (status, created_at DESC);

-- ============================================================================
-- 12. DODO WEBHOOK EVENTS TABLE (Idempotency)
-- ============================================================================
CREATE TABLE dodo_webhook_events (
    event_id VARCHAR(128) PRIMARY KEY,
    event_type VARCHAR(64) NOT NULL,
    user_id VARCHAR(64),
    payload JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
