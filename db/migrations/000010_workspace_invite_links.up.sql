ALTER TABLE workspace_invites
    ADD COLUMN link_token_hash BYTEA,
    ADD CONSTRAINT workspace_invite_link_token_size CHECK (octet_length(link_token_hash) = 32);
