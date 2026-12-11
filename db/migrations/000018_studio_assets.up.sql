CREATE TABLE canvas_studio_assets (
    room_id uuid NOT NULL REFERENCES canvas_studio_rooms(id) ON DELETE CASCADE,
    file_id text NOT NULL CHECK (file_id ~ '^[0-9a-f]{64}$'),
    ciphertext bytea NOT NULL CHECK (octet_length(ciphertext) BETWEEN 29 AND 4194332),
    PRIMARY KEY (room_id, file_id)
);
