ALTER TABLE workspace_invites
    ADD COLUMN expires_at timestamptz,
    ADD COLUMN responded_by varchar(64) REFERENCES users(id) ON DELETE SET NULL;

UPDATE workspace_invites SET expires_at = created_at + interval '7 days';
ALTER TABLE workspace_invites ALTER COLUMN expires_at SET NOT NULL;

UPDATE workspace_invites
SET status = 'expired', updated_at = now()
WHERE status = 'pending' AND expires_at <= now();

CREATE UNIQUE INDEX idx_workspace_invites_one_pending
ON workspace_invites (workspace_id, email_normalized)
WHERE status = 'pending';
