ALTER TABLE workspace_invites
    DROP CONSTRAINT workspace_invite_link_token_size,
    DROP COLUMN link_token_hash;
