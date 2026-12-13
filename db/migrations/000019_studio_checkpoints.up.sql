ALTER TABLE canvas_studio_rooms
    ADD COLUMN checkpoint_sequence integer,
    ADD COLUMN checkpoint_ciphertext bytea,
    ADD CONSTRAINT studio_checkpoint_pair CHECK (
        (checkpoint_sequence IS NULL AND checkpoint_ciphertext IS NULL)
        OR (checkpoint_sequence IS NOT NULL AND checkpoint_ciphertext IS NOT NULL
            AND checkpoint_sequence BETWEEN 1 AND sync_sequence
            AND octet_length(checkpoint_ciphertext) BETWEEN 29 AND 1200028)
    );
