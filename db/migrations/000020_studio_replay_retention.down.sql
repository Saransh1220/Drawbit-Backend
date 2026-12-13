DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM canvas_studio_rooms WHERE sync_floor > 0) THEN
        RAISE EXCEPTION 'Wait for compacted Studio rooms to end or expire before reverting replay retention';
    END IF;
END $$;

DROP TABLE canvas_studio_update_receipts;

ALTER TABLE canvas_studio_rooms
    DROP CONSTRAINT studio_recovery_checkpoint,
    DROP CONSTRAINT studio_replay_window,
    DROP COLUMN recovery_ciphertext,
    DROP COLUMN sync_floor,
    ADD CONSTRAINT canvas_studio_rooms_sync_sequence_check CHECK (sync_sequence BETWEEN 0 AND 16384);
