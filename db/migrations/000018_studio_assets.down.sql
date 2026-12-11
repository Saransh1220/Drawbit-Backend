DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM canvas_studio_assets) THEN
        RAISE EXCEPTION 'End active Studio sessions before removing their assets';
    END IF;
END;
$$;
DROP TABLE canvas_studio_assets;
