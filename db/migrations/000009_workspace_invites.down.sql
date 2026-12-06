DROP INDEX idx_workspace_invites_one_pending;
ALTER TABLE workspace_invites DROP COLUMN responded_by, DROP COLUMN expires_at;
