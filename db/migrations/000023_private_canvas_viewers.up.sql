CREATE TABLE canvas_private_viewers (
    canvas_id varchar(64) NOT NULL REFERENCES drawings(id) ON DELETE CASCADE,
    workspace_id varchar(64) NOT NULL,
    user_id varchar(64) NOT NULL,
    PRIMARY KEY (canvas_id, user_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES workspace_members(workspace_id, user_id) ON DELETE CASCADE
);

CREATE INDEX canvas_private_viewers_membership ON canvas_private_viewers (workspace_id, user_id);

CREATE FUNCTION revoke_canvas_viewers_on_placement_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM canvas_private_viewers WHERE canvas_id = OLD.id;
    RETURN NEW;
END;
$$;

CREATE TRIGGER revoke_canvas_viewers_on_placement_change
AFTER UPDATE OF workspace_id, folder_id, visibility, folder_visibility, deleted_at, encryption_mode, user_id ON drawings
FOR EACH ROW WHEN ((OLD.workspace_id, OLD.folder_id, OLD.visibility, OLD.folder_visibility, OLD.deleted_at, OLD.encryption_mode, OLD.user_id)
    IS DISTINCT FROM (NEW.workspace_id, NEW.folder_id, NEW.visibility, NEW.folder_visibility, NEW.deleted_at, NEW.encryption_mode, NEW.user_id))
EXECUTE FUNCTION revoke_canvas_viewers_on_placement_change();

CREATE FUNCTION revoke_canvas_viewers_on_membership_loss() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM canvas_private_viewers WHERE workspace_id = NEW.workspace_id AND user_id = NEW.user_id;
    RETURN NEW;
END;
$$;

CREATE TRIGGER revoke_canvas_viewers_on_membership_loss
AFTER UPDATE OF status, role ON workspace_members
FOR EACH ROW WHEN (NEW.status <> 'active' OR NEW.role NOT IN ('admin', 'member'))
EXECUTE FUNCTION revoke_canvas_viewers_on_membership_loss();
