ALTER TABLE drawings
    ADD COLUMN team_shared_since_revision bigint NOT NULL DEFAULT 0,
    ADD CONSTRAINT drawings_shared_since_check CHECK (
        team_shared_since_revision >= 0 AND team_shared_since_revision <= revision
        AND (team_shared_since_revision = 0 OR workspace_id IS NOT NULL)
    ),
    DROP CONSTRAINT drawings_receipt_check;

ALTER TABLE drawings ADD CONSTRAINT drawings_receipt_check CHECK (
    num_nonnulls(last_mutation_id, last_mutation_kind, last_mutation_actor_id,
                 last_mutation_mac, last_mutation_key_id) IN (0, 5)
    AND (last_mutation_kind IS NULL OR last_mutation_kind IN ('create', 'save', 'rename', 'delete', 'restore', 'move'))
    AND (last_mutation_mac IS NULL OR octet_length(last_mutation_mac) = 32)
);
