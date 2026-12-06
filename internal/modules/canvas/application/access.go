package application

import (
	"context"
	"errors"
	"net/http"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
)

type MoveCommand struct {
	RevisionCommand
	FolderID, ExpectedVisibility string
}

func (s *Service) MoveTeam(ctx context.Context, owner, workspace string, cmd MoveCommand) (domain.Drawing, error) {
	if !UUID(workspace) || !UUID(cmd.CanvasID) || !UUID(cmd.FolderID) {
		return domain.Drawing{}, api.NewNotFound("Canvas or folder")
	}
	if !UUID(cmd.MutationID) || cmd.ExpectedRevision < 1 || cmd.ExpectedRevision > domain.MaxRevision ||
		(cmd.ExpectedVisibility != "public" && cmd.ExpectedVisibility != "private") {
		return domain.Drawing{}, Validation("Provide a valid mutation ID, expected revision, and destination visibility")
	}
	const operation = string(domain.Moved)
	input := fingerprintInput("team:move:"+workspace, owner, cmd.CanvasID, cmd.FolderID+":"+cmd.ExpectedVisibility,
		cmd.ExpectedRevision, Mutation{ID: cmd.MutationID})
	var ack domain.Drawing
	err := s.repo.Transact(ctx, func(tx Transaction) error {
		user, d, err := s.lockHistoryWrite(ctx, tx, owner, workspace, cmd.CanvasID, false)
		if errors.Is(err, ErrMissing) {
			return api.NewNotFound("Canvas or folder")
		}
		if err != nil {
			return err
		}
		visibility, err := tx.LockTeamFolder(ctx, workspace, cmd.FolderID)
		if errors.Is(err, ErrMissing) {
			return api.NewNotFound("Canvas or folder")
		}
		if err != nil {
			return err
		}
		if visibility != cmd.ExpectedVisibility {
			return &api.AppError{Code: "CANVAS_FOLDER_VISIBILITY_CONFLICT", Message: "The destination folder's visibility changed. Review the folder before moving.", HTTPStatus: http.StatusConflict}
		}
		if d.Receipt.ID == cmd.MutationID {
			ok, err := s.matches(d.Receipt, operation, owner, input)
			if err != nil {
				return err
			}
			if !ok {
				return mutationConflict()
			}
			ack = d
			return nil
		}
		if d.Revision != cmd.ExpectedRevision || d.Revision == domain.MaxRevision {
			return revisionConflict(d.Metadata)
		}
		source := *d.FolderID
		if cmd.FolderID == source {
			return Validation("Choose a different folder")
		}
		sourceVisibility, err := tx.LockTeamFolder(ctx, workspace, source)
		if err != nil {
			return err
		}
		payload, err := s.openPayload(d)
		if err != nil {
			return err
		}
		d.Revision++
		if visibility == "public" && effectiveTeamVisibility(d.Visibility, d.FolderVisibility, sourceVisibility) != "public" {
			d.TeamSharedSinceRevision = d.Revision
		}
		d.FolderID, d.Visibility, d.EditorName = &cmd.FolderID, visibility, user.DisplayName
		key := s.keys.ActiveID()
		mac, err := s.keys.Fingerprint(key, input)
		if err != nil {
			return err
		}
		d.Receipt = domain.Receipt{ID: cmd.MutationID, Operation: operation, ActorID: owner, KeyID: key, MAC: mac}
		ack, err = tx.MoveTeamDrawing(ctx, d, cmd.ExpectedRevision, source)
		if err != nil {
			return err
		}
		if err := s.snapshotScoped(ctx, tx, ack.Metadata, &workspace, domain.Moved, payload, owner); err != nil {
			return err
		}
		return tx.RecordTeamCanvasActivity(ctx, domain.TeamMetadata{Metadata: ack.Metadata, WorkspaceID: workspace,
			FolderID: cmd.FolderID, Visibility: visibility}, owner, "canvas_moved")
	})
	if err != nil {
		return domain.Drawing{}, err
	}
	return ack, nil
}
