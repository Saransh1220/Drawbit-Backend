CREATE TABLE IF NOT EXISTS canvas_assets (
    canvas_id VARCHAR(64) NOT NULL REFERENCES drawings(id) ON DELETE CASCADE,
    file_id text NOT NULL CHECK (file_id ~ '^[0-9a-f]{64}$'),
    mime_type text NOT NULL,
    byte_size integer NOT NULL CHECK (byte_size > 0 AND byte_size <= 4194304),
    width integer NOT NULL DEFAULT 0,
    height integer NOT NULL DEFAULT 0,
    payload_encrypted text NOT NULL,
    rest_key_id text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (canvas_id, file_id)
);

CREATE INDEX IF NOT EXISTS idx_canvas_assets_canvas_id ON canvas_assets (canvas_id);
