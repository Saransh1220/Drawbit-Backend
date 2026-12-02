-- Disposable, pre-release downgrade only. Existing canonical envelopes require this schema.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM drawings WHERE rest_key_id IS NOT NULL)
       OR EXISTS (SELECT 1 FROM drawing_versions WHERE rest_key_id IS NOT NULL) THEN
        RAISE EXCEPTION 'Canonical canvas data exists; disable the capability and retain the schema';
    END IF;
END $$;

DROP INDEX idx_drawing_versions_snapshot_window;
DROP INDEX idx_drawing_versions_history;
DROP INDEX idx_drawings_personal_cloud;

ALTER TABLE drawing_versions
    DROP COLUMN rest_cipher_format, DROP COLUMN rest_key_id, DROP COLUMN e2ee_alg,
    DROP COLUMN e2ee_version, DROP COLUMN label, DROP COLUMN workspace_id, DROP COLUMN source_revision;

ALTER TABLE drawings
    DROP CONSTRAINT drawings_mode_check, DROP CONSTRAINT drawings_visibility_check,
    DROP CONSTRAINT drawings_member_arrays_check,
    DROP COLUMN last_mutation_key_id, DROP COLUMN last_mutation_mac,
    DROP COLUMN last_mutation_actor_id, DROP COLUMN last_mutation_kind, DROP COLUMN last_mutation_id,
    DROP COLUMN rest_cipher_format, DROP COLUMN rest_key_id, DROP COLUMN deleted_by, DROP COLUMN deleted_at,
    DROP COLUMN updated_by_client_id, DROP COLUMN payload_revision, DROP COLUMN revision;
