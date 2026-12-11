ALTER TABLE canvas_assets
    ADD COLUMN IF NOT EXISTS storage_key text NOT NULL DEFAULT '',
    ALTER COLUMN payload_encrypted DROP NOT NULL;
