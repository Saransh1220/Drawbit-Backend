-- Reject downgrade while a committed restore still needs its idempotency receipt.
ALTER TABLE drawings DROP CONSTRAINT drawings_receipt_check;
ALTER TABLE drawings ADD CONSTRAINT drawings_receipt_check CHECK (
    num_nonnulls(last_mutation_id, last_mutation_kind, last_mutation_actor_id,
                 last_mutation_mac, last_mutation_key_id) IN (0, 5)
    AND (last_mutation_kind IS NULL OR last_mutation_kind IN ('create', 'save', 'rename', 'delete'))
    AND (last_mutation_mac IS NULL OR octet_length(last_mutation_mac) = 32)
);

DROP INDEX idx_drawings_personal_trash;
