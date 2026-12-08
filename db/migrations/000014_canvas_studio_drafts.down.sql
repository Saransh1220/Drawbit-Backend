DROP INDEX idx_canvas_studio_drafts;
ALTER TABLE canvas_studio_rooms
    DROP CONSTRAINT canvas_studio_room_identity,
    ALTER COLUMN source_canvas_id SET NOT NULL,
    ALTER COLUMN source_revision SET NOT NULL,
    ALTER COLUMN host_id SET NOT NULL,
    DROP COLUMN host_digest;
