ALTER TABLE drawings DROP CONSTRAINT drawings_receipt_check;
ALTER TABLE drawings ADD CONSTRAINT drawings_receipt_check CHECK (
    num_nonnulls(last_mutation_id, last_mutation_kind, last_mutation_actor_id,
                 last_mutation_mac, last_mutation_key_id) IN (0, 5)
    AND (last_mutation_kind IS NULL OR last_mutation_kind IN ('create', 'save', 'rename', 'delete', 'restore'))
    AND (last_mutation_mac IS NULL OR octet_length(last_mutation_mac) = 32)
);

CREATE INDEX idx_drawings_personal_trash ON drawings (user_id, updated_at DESC, id DESC)
    WHERE deleted_at IS NOT NULL AND workspace_id IS NULL AND folder_id IS NULL
      AND visibility = 'private' AND encryption_mode = 'rest' AND rest_cipher_format = 'rest-aes-gcm-v1';
