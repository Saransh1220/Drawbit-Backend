ALTER TABLE canvas_studio_rooms
    DROP CONSTRAINT canvas_studio_rooms_sync_sequence_check,
    ADD COLUMN sync_floor integer NOT NULL DEFAULT 0,
    ADD COLUMN recovery_ciphertext bytea,
    ADD CONSTRAINT studio_replay_window CHECK (
        sync_floor >= 0 AND sync_sequence BETWEEN sync_floor AND 65536
        AND sync_sequence - sync_floor <= 16384
    ),
    ADD CONSTRAINT studio_recovery_checkpoint CHECK (
        (sync_floor = 0 AND recovery_ciphertext IS NULL)
        OR (sync_floor > 0 AND recovery_ciphertext IS NOT NULL
            AND checkpoint_sequence IS NOT NULL AND checkpoint_sequence > sync_floor
            AND octet_length(recovery_ciphertext) BETWEEN 29 AND 1200028)
    );

CREATE TABLE canvas_studio_update_receipts (
    room_id uuid NOT NULL REFERENCES canvas_studio_rooms(id) ON DELETE CASCADE,
    update_id uuid NOT NULL,
    ciphertext_hash bytea NOT NULL CHECK (octet_length(ciphertext_hash) = 32),
    PRIMARY KEY (room_id, update_id)
);
