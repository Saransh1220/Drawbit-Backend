ALTER TABLE canvas_studio_rooms
    ALTER COLUMN source_canvas_id DROP NOT NULL,
    ALTER COLUMN source_revision DROP NOT NULL,
    ALTER COLUMN host_id DROP NOT NULL,
    ADD COLUMN host_digest bytea,
    ADD CONSTRAINT canvas_studio_room_identity CHECK (
        (host_id IS NOT NULL AND host_digest IS NULL
         AND source_canvas_id IS NOT NULL AND source_revision IS NOT NULL)
        OR (host_id IS NULL AND host_digest IS NOT NULL AND octet_length(host_digest) = 32
            AND source_canvas_id IS NULL AND source_revision IS NULL AND workspace_id IS NULL)
    );

CREATE INDEX idx_canvas_studio_drafts ON canvas_studio_rooms (expires_at)
WHERE host_id IS NULL AND ended_at IS NULL;
