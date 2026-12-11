CREATE TABLE canvas_asset_object_cleanup (
    storage_key text PRIMARY KEY,
    eligible_at timestamptz NOT NULL
);
CREATE INDEX canvas_asset_object_cleanup_due ON canvas_asset_object_cleanup (eligible_at, storage_key);

CREATE FUNCTION queue_deleted_canvas_asset_object() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.storage_key <> '' THEN
        INSERT INTO canvas_asset_object_cleanup (storage_key, eligible_at)
        VALUES (OLD.storage_key, now())
        ON CONFLICT (storage_key) DO NOTHING;
    END IF;
    RETURN OLD;
END;
$$;

CREATE TRIGGER queue_deleted_canvas_asset_object AFTER DELETE ON canvas_assets
FOR EACH ROW EXECUTE FUNCTION queue_deleted_canvas_asset_object();
