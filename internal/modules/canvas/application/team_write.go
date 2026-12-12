package application

import (
	"bytes"
	"context"
	"errors"
	"net/http"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
)

func (s *Service) authorizeTeamWrite(ctx context.Context, tx Transaction, actor, workspace string) (*auth.User, error) {
	user, err := tx.LockAccount(ctx, actor)
	if errors.Is(err, ErrMissing) || (err == nil && (user == nil || user.IsAnonymous)) {
		return nil, api.NewNotFound("Workspace")
	}
	if err != nil {
		return nil, err
	}
	if err = tx.LockOwnedWorkspace(ctx, actor, workspace); errors.Is(err, ErrMissing) {
		return nil, api.NewNotFound("Workspace")
	}
	if err != nil {
		return nil, err
	}
	if !user.HasActivePlus() {
		return nil, &api.AppError{Code: "PLUS_REQUIRED", Message: "Team canvas editing requires an active Plus workspace owner", HTTPStatus: http.StatusPaymentRequired}
	}
	return user, nil
}

// The workspace's owner funds storage. Lock their account before the workspace,
// then recheck the caller's membership after the workspace lock.
func authorizeTeamEdit(ctx context.Context, tx Transaction, actor, workspace string) (string, *string, error) {
	owner, err := tx.TeamWorkspaceOwner(ctx, actor, workspace)
	if errors.Is(err, ErrMissing) {
		return "", nil, api.NewNotFound("Workspace")
	}
	if err != nil {
		return "", nil, err
	}
	entitlement, err := tx.LockAccount(ctx, owner)
	if err != nil {
		return "", nil, err
	}
	if err = tx.LockOwnedWorkspace(ctx, owner, workspace); err != nil {
		if errors.Is(err, ErrMissing) {
			return "", nil, api.NewNotFound("Workspace")
		}
		return "", nil, err
	}
	name, err := tx.TeamEditorName(ctx, actor, workspace)
	if errors.Is(err, ErrMissing) {
		return "", nil, api.NewNotFound("Workspace")
	}
	if err != nil {
		return "", nil, err
	}
	if !domain.CanUsePersonalCloud(entitlement) {
		return "", nil, &api.AppError{Code: "WORKSPACE_PLUS_REQUIRED", Message: "The workspace owner needs an active Plus plan to save team canvases", HTTPStatus: http.StatusPaymentRequired}
	}
	return owner, name, nil
}

func (s *Service) CreateTeam(ctx context.Context, actor, workspace string, cmd CreateCommand) (ack domain.TeamMetadata, err error) {
	if !UUID(workspace) || !UUID(cmd.CanvasID) || cmd.WorkspaceID == nil || *cmd.WorkspaceID != workspace ||
		cmd.FolderID == nil || !UUID(*cmd.FolderID) {
		return ack, Validation("A team canvas requires matching workspace and folder IDs")
	}
	cmd, err = normalizeCreateContent(cmd)
	if err != nil {
		return ack, err
	}
	folder := *cmd.FolderID
	input := fingerprintInput("team:create:"+workspace+":"+folder, actor, cmd.CanvasID, cmd.Title, 0, cmd.Mutation)
	err = s.repo.Transact(ctx, func(tx Transaction) error {
		owner, name, err := authorizeTeamEdit(ctx, tx, actor, workspace)
		if err != nil {
			return err
		}
		visibility, err := tx.LockTeamFolder(ctx, workspace, folder)
		if errors.Is(err, ErrMissing) || (err == nil && actor != owner && visibility != "public") {
			return api.NewNotFound("Folder")
		}
		if err != nil {
			return err
		}
		d := domain.Drawing{Metadata: domain.Metadata{ID: cmd.CanvasID, OwnerID: owner, CreatorID: actor,
			Title: cmd.Title, Revision: 1, CreatorName: name, EditorName: name},
			WorkspaceID: &workspace, FolderID: &folder, Visibility: visibility, PayloadRevision: 1, EncryptionMode: "rest"}
		if err := requireCanvasAssets(ctx, tx, d.ID, cmd.Payload); err != nil {
			return err
		}
		if err := s.seal(&d, "create", actor, input, cmd.Mutation); err != nil {
			return err
		}
		saved, err := tx.Insert(ctx, d, cmd.ClientID)
		inserted := err == nil
		if errors.Is(err, ErrMissing) {
			saved, err = tx.LockTeamDrawing(ctx, owner, workspace, cmd.CanvasID)
			if errors.Is(err, ErrMissing) || (err == nil && (*saved.FolderID != folder || saved.Receipt.ID != cmd.ID)) {
				return mutationConflict()
			}
			if err != nil {
				return err
			}
			matches, err := s.matches(saved.Receipt, "create", actor, input)
			if err != nil {
				return err
			}
			if !matches {
				return mutationConflict()
			}
		} else if err != nil {
			return err
		}
		ack = domain.TeamMetadata{Metadata: saved.Metadata, WorkspaceID: workspace, FolderID: folder,
			Visibility: effectiveTeamVisibility(saved.Visibility, saved.FolderVisibility, visibility)}
		if inserted {
			if err := s.snapshotScoped(ctx, tx, saved.Metadata, &workspace, domain.Created, cmd.Payload, actor); err != nil {
				return err
			}
			return tx.RecordTeamCanvasActivity(ctx, ack, actor, "canvas_created")
		}
		return nil
	})
	return ack, err
}

func (s *Service) SaveTeam(ctx context.Context, actor, workspace string, cmd SaveCommand) (ack domain.TeamMetadata, err error) {
	if !UUID(workspace) {
		return ack, api.NewNotFound("Workspace")
	}
	cmd, err = NormalizeSave(cmd)
	if err != nil {
		return ack, err
	}
	input := fingerprintInput("team:save:"+workspace, actor, cmd.CanvasID, cmd.StudioRoomID, cmd.ExpectedRevision, cmd.Mutation)
	err = s.repo.Transact(ctx, func(tx Transaction) error {
		owner, name, err := authorizeTeamEdit(ctx, tx, actor, workspace)
		if err != nil {
			return err
		}
		d, err := tx.LockTeamDrawing(ctx, owner, workspace, cmd.CanvasID)
		if errors.Is(err, ErrMissing) {
			return api.NewNotFound("Canvas")
		}
		if err != nil {
			return err
		}
		folder := *d.FolderID
		visibility, err := tx.LockTeamFolder(ctx, workspace, folder)
		if err != nil {
			return err
		}
		visibility = effectiveTeamVisibility(d.Visibility, d.FolderVisibility, visibility)
		if actor != owner && visibility != "public" {
			return api.NewNotFound("Canvas")
		}
		if cmd.StudioRoomID != "" && actor != owner {
			return api.NewNotFound("Live session")
		}
		meta := d.Metadata
		changed := false
		appliedStudio := false
		if d.Receipt.ID == cmd.ID {
			matches, err := s.matches(d.Receipt, "save", actor, input)
			if err != nil {
				return err
			}
			if !matches {
				return mutationConflict()
			}
		} else {
			if d.Revision != cmd.ExpectedRevision || d.Revision == domain.MaxRevision {
				return revisionConflict(meta)
			}
			prior, err := s.openPayload(d)
			if err != nil {
				return err
			}
			if cmd.StudioRoomID != "" {
				if err := prepareStudioResult(ctx, tx, actor, &workspace, &cmd, prior); err != nil {
					return err
				}
			}
			changed = !bytes.Equal(prior, cmd.Payload)
			if changed && cmd.StudioRoomID == "" {
				last, err := tx.LastCheckpoint(ctx, d.ID)
				if err != nil {
					return err
				}
				if last.IsZero() {
					if err := s.snapshotScoped(ctx, tx, d.Metadata, &workspace, domain.Autosaved, prior, d.LastEditorID()); err != nil {
						return err
					}
				}
			}
			d.Revision++
			d.PayloadRevision = d.Revision
			d.EditorName = name
			if err := requireCanvasAssets(ctx, tx, d.ID, cmd.Payload); err != nil {
				return err
			}
			if err := s.seal(&d, "save", actor, input, cmd.Mutation); err != nil {
				return err
			}
			meta, err = tx.SaveTeamDrawing(ctx, d, cmd.ExpectedRevision, cmd.ClientID)
			appliedStudio = cmd.StudioRoomID != ""
			if err != nil {
				return err
			}
		}
		ack = domain.TeamMetadata{Metadata: meta, WorkspaceID: workspace, FolderID: folder,
			Visibility: visibility}
		if appliedStudio {
			if err := s.snapshotStudioResult(ctx, tx, ack.Metadata, &workspace, cmd.Payload, actor); err != nil {
				return err
			}
			if changed {
				return tx.RecordTeamCanvasActivity(ctx, ack, actor, "canvas_updated")
			}
			return nil
		}
		if changed {
			last, err := tx.LastCheckpoint(ctx, ack.ID)
			if err != nil {
				return err
			}
			if ack.UpdatedAt.Sub(last) >= domain.ActiveCheckpointInterval {
				if err := s.snapshotScoped(ctx, tx, ack.Metadata, &workspace, domain.Autosaved, cmd.Payload, actor); err != nil {
					return err
				}
			} else if err := tx.ScheduleCheckpoint(ctx, ack.Metadata, checkpointDue(ack.UpdatedAt)); err != nil {
				return err
			}
			return tx.RecordTeamCanvasActivity(ctx, ack, actor, "canvas_updated")
		}
		return nil
	})
	return ack, err
}

func effectiveTeamVisibility(canvas, recordedFolder, folder string) string {
	if canvas == "public" && recordedFolder == "public" && folder == "public" {
		return "public"
	}
	return "private"
}

func (s *Service) DeleteTeam(ctx context.Context, actor, workspace string, cmd RevisionCommand) (domain.Drawing, error) {
	if !UUID(workspace) || !UUID(cmd.CanvasID) {
		return domain.Drawing{}, api.NewNotFound("Canvas")
	}
	if !UUID(cmd.MutationID) || cmd.ExpectedRevision < 1 || cmd.ExpectedRevision > domain.MaxRevision {
		return domain.Drawing{}, Validation("A valid mutationId and positive safe-integer expectedRevision are required")
	}
	const operation = string(domain.Deleted)
	input := fingerprintInput("team:delete:"+workspace, actor, cmd.CanvasID, "", cmd.ExpectedRevision, Mutation{ID: cmd.MutationID})
	var result domain.Drawing
	err := s.repo.Transact(ctx, func(tx Transaction) error {
		user, err := s.authorizeTeamWrite(ctx, tx, actor, workspace)
		if err != nil {
			return err
		}
		d, err := tx.LockTeamLifecycleDrawing(ctx, actor, workspace, cmd.CanvasID)
		if errors.Is(err, ErrMissing) {
			return api.NewNotFound("Canvas")
		}
		if err != nil {
			return err
		}
		if d.Receipt.ID == cmd.MutationID {
			matches, err := s.matches(d.Receipt, operation, actor, input)
			if err != nil {
				return err
			}
			if matches && d.DeletedAt != nil {
				result = d
				return nil
			}
			if d.DeletedAt == nil {
				return mutationConflict()
			}
		}
		if d.DeletedAt != nil {
			return api.NewNotFound("Canvas")
		}
		if d.Revision != cmd.ExpectedRevision || d.Revision == domain.MaxRevision {
			return revisionConflict(d.Metadata)
		}
		folder := *d.FolderID
		visibility, err := tx.LockTeamFolder(ctx, workspace, folder)
		if err != nil {
			return err
		}
		prior := d.Metadata
		payload, err := s.openPayload(d)
		if err != nil {
			return err
		}
		key := s.keys.ActiveID()
		mac, err := s.keys.Fingerprint(key, input)
		if err != nil {
			return err
		}
		d.Revision++
		d.EditorName = user.DisplayName
		d.Receipt = domain.Receipt{ID: cmd.MutationID, Operation: operation, ActorID: actor, KeyID: key, MAC: mac}
		result, err = tx.DeleteTeamDrawing(ctx, d, cmd.ExpectedRevision)
		if err != nil {
			return err
		}
		prior.UpdatedAt, prior.EditorName = result.UpdatedAt, user.DisplayName
		if err := s.snapshotScoped(ctx, tx, prior, &workspace, domain.Deleted, payload, actor); err != nil {
			return err
		}
		return tx.RecordTeamCanvasActivity(ctx, domain.TeamMetadata{Metadata: result.Metadata,
			WorkspaceID: workspace, FolderID: folder,
			Visibility: effectiveTeamVisibility(result.Visibility, result.FolderVisibility, visibility)}, actor, "canvas_deleted")
	})
	return result, err
}
