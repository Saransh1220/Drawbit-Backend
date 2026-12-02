-- Preserve legacy payloads and the standalone drawing_notes table.
DO $$
DECLARE invalid_rows bigint;
BEGIN
    SELECT count(*) INTO invalid_rows FROM drawings
    WHERE encryption_mode NOT IN ('rest', 'share')
       OR visibility NOT IN ('private', 'public', 'workspace-public')
       OR folder_visibility NOT IN ('private', 'public', 'workspace-public')
       OR jsonb_typeof(private_member_ids) <> 'array'
       OR jsonb_typeof(collaborator_ids) <> 'array'
       OR jsonb_typeof(favorite_user_ids) <> 'array'
       OR workspace_id = 'personal'
       OR EXISTS (SELECT 1 FROM folders f WHERE f.id = drawings.folder_id
                  AND f.workspace_id IS DISTINCT FROM drawings.workspace_id);
    IF invalid_rows > 0 THEN
        RAISE EXCEPTION 'Canvas migration requires an audit of % incompatible drawing rows', invalid_rows;
    END IF;
END $$;

UPDATE drawings SET visibility = 'public' WHERE visibility = 'workspace-public';
UPDATE drawings SET folder_visibility = 'public' WHERE folder_visibility = 'workspace-public';

ALTER TABLE drawings
    ADD COLUMN revision bigint NOT NULL DEFAULT 1,
    ADD COLUMN payload_revision bigint NOT NULL DEFAULT 1,
    ADD COLUMN updated_by_client_id varchar(64),
    ADD COLUMN deleted_at timestamptz,
    ADD COLUMN deleted_by varchar(64),
    ADD COLUMN rest_key_id varchar(64),
    ADD COLUMN rest_cipher_format varchar(32),
    ADD COLUMN last_mutation_id uuid,
    ADD COLUMN last_mutation_kind varchar(16),
    ADD COLUMN last_mutation_actor_id varchar(64),
    ADD COLUMN last_mutation_mac bytea,
    ADD COLUMN last_mutation_key_id varchar(64),
    ADD CONSTRAINT drawings_revisions_check CHECK (payload_revision > 0 AND revision >= payload_revision),
    ADD CONSTRAINT drawings_mode_check CHECK (encryption_mode IN ('rest', 'share')),
    ADD CONSTRAINT drawings_visibility_check CHECK (visibility IN ('private', 'public') AND folder_visibility IN ('private', 'public')),
    ADD CONSTRAINT drawings_member_arrays_check CHECK (
        jsonb_typeof(private_member_ids) = 'array'
        AND jsonb_typeof(collaborator_ids) = 'array'
        AND jsonb_typeof(favorite_user_ids) = 'array'),
    ADD CONSTRAINT drawings_envelope_check CHECK (
        (rest_key_id IS NULL AND rest_cipher_format IS NULL)
        OR (rest_key_id IS NOT NULL AND rest_cipher_format IS NOT NULL
            AND elements_encrypted IS NOT NULL AND encryption_mode = 'rest')),
    ADD CONSTRAINT drawings_tombstone_check CHECK ((deleted_at IS NULL) = (deleted_by IS NULL)),
    ADD CONSTRAINT drawings_receipt_check CHECK (
        num_nonnulls(last_mutation_id, last_mutation_kind, last_mutation_actor_id,
                     last_mutation_mac, last_mutation_key_id) IN (0, 5)
        AND (last_mutation_kind IS NULL OR last_mutation_kind IN ('create', 'save', 'rename', 'delete'))
        AND (last_mutation_mac IS NULL OR octet_length(last_mutation_mac) = 32));

ALTER TABLE drawing_versions
    ADD COLUMN source_revision bigint,
    ADD COLUMN workspace_id varchar(64),
    ADD COLUMN label varchar(100),
    ADD COLUMN e2ee_version int,
    ADD COLUMN e2ee_alg varchar(64),
    ADD COLUMN rest_key_id varchar(64),
    ADD COLUMN rest_cipher_format varchar(32),
    ADD CONSTRAINT drawing_versions_revision_check CHECK (source_revision IS NULL OR source_revision > 0),
    ADD CONSTRAINT drawing_versions_envelope_check CHECK (
        (rest_key_id IS NULL AND rest_cipher_format IS NULL)
        OR (rest_key_id IS NOT NULL AND rest_cipher_format IS NOT NULL
            AND source_revision IS NOT NULL AND label IS NOT NULL
            AND elements_encrypted IS NOT NULL AND payload_mode = 'rest'));

CREATE INDEX idx_drawings_personal_cloud ON drawings (user_id, updated_at DESC, id DESC)
WHERE workspace_id IS NULL AND folder_id IS NULL AND deleted_at IS NULL
    AND visibility = 'private' AND encryption_mode = 'rest' AND rest_cipher_format = 'rest-aes-gcm-v1';

CREATE INDEX idx_drawing_versions_history ON drawing_versions (drawing_id, created_at DESC, id DESC);
CREATE INDEX idx_drawing_versions_snapshot_window ON drawing_versions (drawing_id, created_at DESC)
WHERE reason IN ('create', 'autosave') AND source_revision IS NOT NULL;
