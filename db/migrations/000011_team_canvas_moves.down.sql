DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM drawings WHERE team_shared_since_revision > 0) THEN
        RAISE EXCEPTION 'Cannot remove the restore boundary for previously private team canvases';
    END IF;
END $$;

UPDATE drawings SET last_mutation_id=NULL, last_mutation_kind=NULL, last_mutation_actor_id=NULL,
    last_mutation_mac=NULL, last_mutation_key_id=NULL WHERE last_mutation_kind='move';

ALTER TABLE drawings DROP CONSTRAINT drawings_receipt_check,
    DROP CONSTRAINT drawings_shared_since_check, DROP COLUMN team_shared_since_revision;

ALTER TABLE drawings ADD CONSTRAINT drawings_receipt_check CHECK (
    num_nonnulls(last_mutation_id, last_mutation_kind, last_mutation_actor_id,
                 last_mutation_mac, last_mutation_key_id) IN (0, 5)
    AND (last_mutation_kind IS NULL OR last_mutation_kind IN ('create', 'save', 'rename', 'delete', 'restore'))
    AND (last_mutation_mac IS NULL OR octet_length(last_mutation_mac) = 32)
);
