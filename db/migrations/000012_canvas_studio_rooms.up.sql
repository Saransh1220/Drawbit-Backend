CREATE TABLE canvas_studio_rooms (
    id uuid PRIMARY KEY,
    source_canvas_id varchar(64) NOT NULL REFERENCES drawings(id) ON DELETE CASCADE,
    workspace_id varchar(64) REFERENCES workspaces(id) ON DELETE CASCADE,
    host_id varchar(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_revision bigint NOT NULL CHECK (source_revision > 0),
    includes_notes boolean NOT NULL,
    sealed_snapshot bytea,
    link_digest bytea,
    link_generation integer NOT NULL DEFAULT 1 CHECK (link_generation > 0),
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    expires_at timestamptz NOT NULL DEFAULT (statement_timestamp() + interval '4 hours'),
    ended_at timestamptz,
    CHECK (expires_at > created_at),
    CHECK (
        (ended_at IS NULL AND sealed_snapshot IS NOT NULL AND link_digest IS NOT NULL)
        OR (ended_at IS NOT NULL AND sealed_snapshot IS NULL AND link_digest IS NULL)
    ),
    CHECK (octet_length(link_digest) = 32),
    CHECK (octet_length(sealed_snapshot) BETWEEN 29 AND 1200028)
);

CREATE INDEX idx_canvas_studio_rooms_host ON canvas_studio_rooms (host_id, expires_at);
CREATE INDEX idx_canvas_studio_rooms_expiry ON canvas_studio_rooms (expires_at, id);
CREATE INDEX idx_canvas_studio_rooms_source ON canvas_studio_rooms (source_canvas_id);
CREATE INDEX idx_canvas_studio_rooms_workspace ON canvas_studio_rooms (workspace_id);

CREATE TABLE canvas_studio_guests (
    room_id uuid NOT NULL REFERENCES canvas_studio_rooms(id) ON DELETE CASCADE,
    id uuid NOT NULL,
    display_name varchar(60) NOT NULL CHECK (char_length(display_name) > 0),
    credential_digest bytea NOT NULL CHECK (octet_length(credential_digest) = 32),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (room_id, id),
    UNIQUE (room_id, credential_digest)
);
