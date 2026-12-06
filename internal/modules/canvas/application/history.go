package application

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
)

func (s *Service) History(ctx context.Context, owner, id, after string, limit int) ([]domain.Version, error) {
	return s.ScopedHistory(ctx, owner, "", id, after, limit)
}

func (s *Service) ScopedHistory(ctx context.Context, owner, workspace, id, after string, limit int) ([]domain.Version, error) {
	if !UUID(id) || (workspace != "" && !UUID(workspace)) {
		return nil, api.NewNotFound("Canvas")
	}
	afterRetained := after == domain.RetainedVersion && workspace != ""
	if afterRetained {
		after = ""
	}
	items, err := s.repo.History(ctx, owner, workspace, id, after, limit)
	if errors.Is(err, ErrMissing) {
		return nil, api.NewNotFound("Canvas or version")
	}
	if err != nil || workspace == "" || after != "" {
		return items, err
	}
	drawing, err := s.repo.TeamHistoryDrawing(ctx, owner, workspace, id)
	if errors.Is(err, ErrMissing) && !afterRetained {
		return items, nil
	}
	if errors.Is(err, ErrMissing) {
		return nil, api.NewNotFound("Canvas or version")
	}
	if err != nil || afterRetained {
		return items, err
	}
	if len(items) > 0 && items[0].Reason == domain.Deleted && items[0].SourceRevision == drawing.Revision-1 {
		return items, nil
	}
	return append([]domain.Version{retainedVersion(drawing)}, items...), nil
}

func retainedVersion(d domain.Drawing) domain.Version {
	v := domain.Version{ID: domain.RetainedVersion, DrawingID: d.ID, Title: d.Title,
		SourceRevision: d.PayloadRevision, CreatedAt: *d.DeletedAt, Reason: domain.Deleted, Label: "At deletion"}
	if d.EditorName != nil {
		v.ActorName = *d.EditorName
	}
	return v
}

func (s *Service) PreviewVersion(ctx context.Context, owner, canvasID, versionID string) (domain.Version, json.RawMessage, error) {
	return s.ScopedPreviewVersion(ctx, owner, "", canvasID, versionID)
}

func (s *Service) ScopedPreviewVersion(ctx context.Context, owner, workspace, id, versionID string) (domain.Version, json.RawMessage, error) {
	retained := versionID == domain.RetainedVersion && workspace != ""
	if !UUID(id) || (!retained && !UUID(versionID)) || (workspace != "" && !UUID(workspace)) {
		return domain.Version{}, nil, api.NewNotFound("Canvas or version")
	}
	if retained {
		d, err := s.repo.TeamHistoryDrawing(ctx, owner, workspace, id)
		if errors.Is(err, ErrMissing) {
			err = api.NewNotFound("Canvas or version")
		}
		if err != nil {
			return domain.Version{}, nil, err
		}
		payload, err := s.openPayload(d)
		return retainedVersion(d), payload, err
	}
	version, err := s.repo.ReadVersion(ctx, owner, workspace, id, versionID)
	if errors.Is(err, ErrMissing) {
		err = api.NewNotFound("Canvas or version")
	}
	if err != nil {
		return domain.Version{}, nil, err
	}
	payload, err := s.openVersion(version)
	return version, payload, err
}

func (s *Service) openVersion(version domain.Version) (json.RawMessage, error) {
	payload, err := s.keys.Open(version.KeyID, version.Ciphertext,
		aad(version.KeyID, version.DrawingID, version.ID, version.SourceRevision), MaxSceneBytes)
	if err != nil || !json.Valid(payload) {
		return nil, errors.New("canvas snapshot unreadable")
	}
	return payload, nil
}

func (s *Service) lockHistoryWrite(ctx context.Context, tx Transaction, owner, workspace, id string, includeDeleted bool) (*auth.User, domain.Drawing, error) {
	if workspace != "" {
		user, err := s.authorizeTeamWrite(ctx, tx, owner, workspace)
		if err != nil {
			return nil, domain.Drawing{}, err
		}
		if includeDeleted {
			d, err := tx.LockTeamLifecycleDrawing(ctx, owner, workspace, id)
			return user, d, err
		}
		d, err := tx.LockTeamDrawing(ctx, owner, workspace, id)
		return user, d, err
	}
	user, err := s.authorizeWrite(ctx, tx, owner)
	if err != nil {
		return nil, domain.Drawing{}, err
	}
	d, err := tx.LockLifecycleDrawing(ctx, owner, id)
	if err == nil && (!domain.OwnsPersonal(owner, d) || (!includeDeleted && d.DeletedAt != nil)) {
		err = ErrMissing
	}
	return user, d, err
}

func versionInScope(v domain.Version, workspace string) bool {
	if workspace == "" {
		return v.WorkspaceID == nil
	}
	return v.WorkspaceID != nil && *v.WorkspaceID == workspace
}

func (s *Service) Restore(ctx context.Context, owner string, cmd RevisionCommand, versionID string) (domain.Metadata, json.RawMessage, error) {
	d, payload, err := s.ScopedRestore(ctx, owner, "", cmd, versionID)
	return d.Metadata, payload, err
}

func (s *Service) ScopedRestore(ctx context.Context, owner, workspace string, cmd RevisionCommand, versionID string) (domain.Drawing, json.RawMessage, error) {
	retained := workspace != "" && versionID == domain.RetainedVersion
	if !UUID(cmd.CanvasID) || (!retained && !UUID(versionID)) || (workspace != "" && !UUID(workspace)) {
		return domain.Drawing{}, nil, api.NewNotFound("Canvas or version")
	}
	if !UUID(cmd.MutationID) || cmd.ExpectedRevision < 1 || cmd.ExpectedRevision > domain.MaxRevision {
		return domain.Drawing{}, nil, Validation("A valid mutationId and positive safe-integer expectedRevision are required")
	}
	const operation = string(domain.Restored)
	scope := operation
	if workspace != "" {
		scope += ":" + workspace
	}
	input := fingerprintInput(scope, owner, cmd.CanvasID, versionID, cmd.ExpectedRevision, Mutation{ID: cmd.MutationID})
	var ack domain.Drawing
	var restored json.RawMessage
	err := s.repo.Transact(ctx, func(tx Transaction) error {
		user, d, err := s.lockHistoryWrite(ctx, tx, owner, workspace, cmd.CanvasID, true)
		if errors.Is(err, ErrMissing) {
			return api.NewNotFound("Canvas or version")
		}
		if err != nil {
			return err
		}
		if workspace != "" {
			folder, err := tx.LockTeamFolder(ctx, workspace, *d.FolderID)
			if err != nil {
				return err
			}
			d.Visibility = effectiveTeamVisibility(d.Visibility, d.FolderVisibility, folder)
		}
		if d.Receipt.ID == cmd.MutationID {
			match, err := s.matches(d.Receipt, operation, owner, input)
			if err != nil {
				return err
			}
			if !match || d.DeletedAt != nil {
				return mutationConflict()
			}
			ack = d
			restored, err = s.openPayload(d)
			return err
		}
		if d.Revision != cmd.ExpectedRevision || d.Revision == domain.MaxRevision {
			return revisionConflict(d.Metadata)
		}
		prior := d.Metadata
		if retained {
			if d.DeletedAt == nil {
				return api.NewNotFound("Canvas or version")
			}
			restored, err = s.openPayload(d)
		} else {
			version, findErr := tx.FindVersion(ctx, d.ID, versionID)
			if errors.Is(findErr, ErrMissing) || (findErr == nil && !versionInScope(version, workspace)) {
				return api.NewNotFound("Canvas or version")
			}
			if findErr != nil {
				return findErr
			}
			if d.Visibility == "public" && version.SourceRevision < d.TeamSharedSinceRevision {
				return &api.AppError{Code: "CANVAS_RESTORE_PRIVATE_VERSION", Message: "Move the canvas to a private folder before restoring this version.", HTTPStatus: http.StatusConflict}
			}
			restored, err = s.openVersion(version)
			d.Title = version.Title
		}
		if err != nil {
			return err
		}
		var previous json.RawMessage
		if d.DeletedAt == nil {
			previous, err = s.openPayload(d)
			if err != nil {
				return err
			}
		}
		d.Revision++
		d.PayloadRevision = d.Revision
		d.EditorName = user.DisplayName
		if err := s.seal(&d, operation, owner, input, Mutation{ID: cmd.MutationID, Payload: restored}); err != nil {
			return err
		}
		d.Metadata, err = tx.RestoreDrawing(ctx, d, cmd.ExpectedRevision)
		if err != nil {
			return err
		}
		d.DeletedAt = nil
		ack = d
		if previous != nil {
			prior.UpdatedAt, prior.EditorName = ack.UpdatedAt, user.DisplayName
			if err := s.snapshotScoped(ctx, tx, prior, d.WorkspaceID, domain.BeforeRestore, previous, owner); err != nil {
				return err
			}
		}
		if err := s.snapshotScoped(ctx, tx, ack.Metadata, d.WorkspaceID, domain.Restored, restored, owner); err != nil {
			return err
		}
		if d.WorkspaceID != nil {
			return tx.RecordTeamCanvasActivity(ctx, domain.TeamMetadata{Metadata: d.Metadata,
				WorkspaceID: *d.WorkspaceID, FolderID: *d.FolderID, Visibility: d.Visibility}, owner, "canvas_restored")
		}
		return nil
	})
	if err != nil {
		return domain.Drawing{}, nil, err
	}
	return ack, restored, nil
}
