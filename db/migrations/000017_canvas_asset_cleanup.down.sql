DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM canvas_asset_object_cleanup)
       OR EXISTS (SELECT 1 FROM canvas_assets WHERE storage_key <> '') THEN
        RAISE EXCEPTION 'Retain canvas asset cleanup until R2 objects and pending cleanup have been migrated';
    END IF;
END;
$$;
DROP TRIGGER queue_deleted_canvas_asset_object ON canvas_assets;
DROP FUNCTION queue_deleted_canvas_asset_object();
DROP TABLE canvas_asset_object_cleanup;
