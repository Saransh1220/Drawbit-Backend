package application

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
)

type RevisionCommand struct {
	CanvasID, MutationID string
	ExpectedRevision     int64
}

func (s *Service) Rename(ctx context.Context, owner string, cmd RevisionCommand, title string) (domain.Metadata, error) {
	d, err := s.RenameScoped(ctx, owner, "", cmd, title)
	return d.Metadata, err
}

func (s *Service) RenameScoped(ctx context.Context, owner, workspace string, cmd RevisionCommand, title string) (domain.Drawing, error) {
	title = strings.TrimSpace(title)
	if title == "" || !utf8.ValidString(title) || utf8.RuneCountInString(title) > 100 || strings.ContainsRune(title, 0) {
		return domain.Drawing{}, Validation("Title must contain 1–100 characters and no null character")
	}
	return s.changeLifecycle(ctx, owner, workspace, cmd, domain.Renamed, title)
}

func (s *Service) Delete(ctx context.Context, owner string, cmd RevisionCommand) (domain.Drawing, error) {
	return s.changeLifecycle(ctx, owner, "", cmd, domain.Deleted, "")
}

func (s *Service) changeLifecycle(ctx context.Context, owner, workspace string, cmd RevisionCommand, reason domain.SnapshotReason, title string) (domain.Drawing, error) {
	if !UUID(cmd.CanvasID) || (workspace != "" && !UUID(workspace)) {
		return domain.Drawing{}, appErrors.NewNotFound("Canvas")
	}
	if !UUID(cmd.MutationID) || cmd.ExpectedRevision < 1 || cmd.ExpectedRevision > domain.MaxRevision {
		return domain.Drawing{}, Validation("A valid mutationId and positive safe-integer expectedRevision are required")
	}
	deleting := reason == domain.Deleted
	op := string(reason)
	scope := op
	if workspace != "" {
		scope = "team:" + op + ":" + workspace
	}
	input := fingerprintInput(scope, owner, cmd.CanvasID, title, cmd.ExpectedRevision, Mutation{ID: cmd.MutationID})
	var result domain.Drawing
	err := s.repo.Transact(ctx, func(tx Transaction) error {
		user, d, err := s.lockHistoryWrite(ctx, tx, owner, workspace, cmd.CanvasID, true)
		if errors.Is(err, ErrMissing) {
			return appErrors.NewNotFound("Canvas")
		}
		if err != nil {
			return err
		}
		visibility := d.Visibility
		if workspace != "" {
			folderVisibility, err := tx.LockTeamFolder(ctx, workspace, *d.FolderID)
			if errors.Is(err, ErrMissing) {
				return appErrors.NewNotFound("Canvas")
			}
			if err != nil {
				return err
			}
			visibility = effectiveTeamVisibility(d.Visibility, d.FolderVisibility, folderVisibility)
		}
		if d.Receipt.ID == cmd.MutationID && (d.DeletedAt == nil || deleting) {
			match, err := s.matches(d.Receipt, op, owner, input)
			if err != nil {
				return err
			}
			if match && deleting == (d.DeletedAt != nil) {
				result = d
				result.Visibility = visibility
				return nil
			}
			if d.DeletedAt == nil {
				return mutationConflict()
			}
		}
		if d.DeletedAt != nil {
			return appErrors.NewNotFound("Canvas")
		}
		if d.Revision != cmd.ExpectedRevision || d.Revision == domain.MaxRevision {
			return revisionConflict(d.Metadata)
		}
		payload, err := s.keys.Open(d.KeyID, d.Ciphertext, aad(d.KeyID, d.ID, "", d.PayloadRevision), MaxSceneBytes)
		if err != nil {
			return err
		}
		prior := d.Metadata
		d.Revision++
		d.EditorName = user.DisplayName
		if !deleting {
			d.Title = title
		}
		key := s.keys.ActiveID()
		mac, err := s.keys.Fingerprint(key, input)
		if err != nil {
			return err
		}
		d.Receipt = domain.Receipt{ID: cmd.MutationID, Operation: op, ActorID: owner, KeyID: key, MAC: mac}
		result, err = tx.ChangeLifecycle(ctx, d, cmd.ExpectedRevision, deleting)
		if err != nil {
			return err
		}
		snapshot := result.Metadata
		if deleting {
			snapshot.Title, snapshot.Revision = prior.Title, prior.Revision
		}
		if err := s.snapshotScoped(ctx, tx, snapshot, d.WorkspaceID, reason, payload, owner); err != nil {
			return err
		}
		result.Visibility = visibility
		if workspace != "" {
			return tx.RecordTeamCanvasActivity(ctx, domain.TeamMetadata{
				Metadata: result.Metadata, WorkspaceID: workspace, FolderID: *d.FolderID, Visibility: visibility,
			}, owner, "canvas_renamed")
		}
		return nil
	})
	if err != nil {
		return domain.Drawing{}, err
	}
	return result, nil
}
