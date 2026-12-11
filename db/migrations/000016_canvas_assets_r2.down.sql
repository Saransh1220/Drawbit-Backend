DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM canvas_assets WHERE storage_key <> '') THEN
        RAISE EXCEPTION 'Migrate R2-backed assets before removing their storage references';
    END IF;
END;
$$;
ALTER TABLE canvas_assets
    ALTER COLUMN payload_encrypted SET NOT NULL,
    DROP COLUMN storage_key;
