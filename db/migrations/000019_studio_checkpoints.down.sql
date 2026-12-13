ALTER TABLE canvas_studio_rooms
    DROP CONSTRAINT studio_checkpoint_pair,
    DROP COLUMN checkpoint_ciphertext,
    DROP COLUMN checkpoint_sequence;
