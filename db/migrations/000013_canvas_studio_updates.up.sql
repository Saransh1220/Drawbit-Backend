ALTER TABLE canvas_studio_rooms
    ADD COLUMN sync_sequence integer NOT NULL DEFAULT 0 CHECK (sync_sequence BETWEEN 0 AND 16384),
    ADD COLUMN sync_bytes integer NOT NULL DEFAULT 0 CHECK (sync_bytes BETWEEN 0 AND 25165824);

CREATE TABLE canvas_studio_updates (
    room_id uuid NOT NULL REFERENCES canvas_studio_rooms(id) ON DELETE CASCADE,
    sequence integer NOT NULL CHECK (sequence > 0),
    update_id uuid NOT NULL,
    ciphertext bytea NOT NULL CHECK (octet_length(ciphertext) BETWEEN 29 AND 131072),
    PRIMARY KEY (room_id, sequence),
    UNIQUE (room_id, update_id)
);
