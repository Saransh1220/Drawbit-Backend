package application

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
)

func checkpointDue(updated time.Time) *time.Time {
	due := updated.Add(domain.IdleCheckpointDelay)
	return &due
}

func (s *Service) CheckpointIdleCanvases(ctx context.Context) error {
	items, err := s.repo.DueCheckpoints(ctx, 32)
	if err != nil {
		return err
	}
	var failure error
	for _, item := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err = s.repo.Transact(ctx, func(tx Transaction) error {
			user, err := tx.LockAccount(ctx, item.OwnerID)
			if errors.Is(err, ErrMissing) || (err == nil && !domain.CanUsePersonalCloud(user)) {
				return nil
			}
			if err != nil {
				return err
			}
			var d domain.Drawing
			if item.WorkspaceID != nil {
				err = tx.LockOwnedWorkspace(ctx, item.OwnerID, *item.WorkspaceID)
				if err == nil {
					d, err = tx.LockDueTeamDrawing(ctx, item.OwnerID, *item.WorkspaceID, item.CanvasID)
				}
			} else {
				d, err = tx.LockDueDrawing(ctx, item.OwnerID, item.CanvasID)
				if err == nil && !domain.CanAccessPersonal(item.OwnerID, d) {
					return nil
				}
			}
			if errors.Is(err, ErrMissing) {
				return nil
			}
			if err != nil {
				return err
			}
			payload, err := s.keys.Open(d.KeyID, d.Ciphertext, aad(d.KeyID, d.ID, "", d.PayloadRevision), MaxSceneBytes)
			if err != nil {
				return err
			}
			return s.snapshotScoped(ctx, tx, d.Metadata, d.WorkspaceID, domain.Autosaved, payload, d.LastEditorID())
		})
		if err != nil {
			failure = err
		}
	}
	return failure
}

func (s *Service) NameCheckpoint(ctx context.Context, owner string, cmd RevisionCommand, name string) (domain.Version, error) {
	return s.NameScopedCheckpoint(ctx, owner, "", cmd, name)
}

func (s *Service) NameScopedCheckpoint(ctx context.Context, owner, workspace string, cmd RevisionCommand, name string) (domain.Version, error) {
	if !UUID(cmd.CanvasID) || (workspace != "" && !UUID(workspace)) {
		return domain.Version{}, appErrors.NewNotFound("Canvas")
	}
	name = strings.TrimSpace(name)
	if !UUID(cmd.MutationID) || cmd.ExpectedRevision < 1 || cmd.ExpectedRevision > domain.MaxRevision ||
		name == "" || utf8.RuneCountInString(name) > 80 || strings.ContainsRune(name, 0) {
		return domain.Version{}, Validation("Provide a revision, mutation ID, and version name from 1 to 80 characters")
	}
	versionID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("drawbit:named:"+cmd.CanvasID+":"+owner+":"+cmd.MutationID)).String()
	var result domain.Version
	err := s.repo.Transact(ctx, func(tx Transaction) error {
		user, d, err := s.lockHistoryWrite(ctx, tx, owner, workspace, cmd.CanvasID, false)
		if errors.Is(err, ErrMissing) {
			return appErrors.NewNotFound("Canvas")
		}
		if err != nil {
			return err
		}
		existing, err := tx.FindVersion(ctx, d.ID, versionID)
		if err == nil {
			if !versionInScope(existing, workspace) || existing.Reason != domain.Named || existing.SourceRevision != cmd.ExpectedRevision || existing.Label != name {
				return mutationConflict()
			}
			result = existing
			return nil
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		if d.Revision != cmd.ExpectedRevision {
			return revisionConflict(d.Metadata)
		}
		payload, err := s.keys.Open(d.KeyID, d.Ciphertext, aad(d.KeyID, d.ID, "", d.PayloadRevision), MaxSceneBytes)
		if err != nil {
			return err
		}
		result = domain.Version{ID: versionID, DrawingID: d.ID, Title: d.Title, ActorID: owner, KeyID: s.keys.ActiveID(),
			SourceRevision: d.Revision, Reason: domain.Named, Label: name, CreatedAt: time.Now().UTC(), WorkspaceID: d.WorkspaceID}
		if user.DisplayName != nil {
			result.ActorName = *user.DisplayName
		}
		return s.writeCheckpoint(ctx, tx, d.Metadata, result, payload)
	})
	if err != nil {
		return domain.Version{}, err
	}
	return result, nil
}
