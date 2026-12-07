package application

import (
	"context"
	"net/http"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/workspace/domain"
	api "github.com/drawbit/backend/pkg/errors"
)

type FolderDeleteInput struct {
	DestinationFolderID string `json:"destinationFolderId,omitempty"`
	ExpectedVisibility  string `json:"expectedVisibility,omitempty"`
	Review              string `json:"review,omitempty"`
}

func (s *Service) FolderImpact(ctx context.Context, actor, workspace, id string) (impact domain.FolderImpact, err error) {
	err = s.manage(ctx, actor, workspace, func(tx Store, user *auth.User, _ domain.Workspace) error {
		folder, err := tx.Folder(ctx, workspace, id)
		if err != nil {
			return err
		}
		impact, err = tx.FolderImpact(ctx, folder, user.ID)
		return err
	})
	return impact, err
}

func folderImpactConflict(message string) error {
	return &api.AppError{Code: "FOLDER_IMPACT_CHANGED", Message: message, HTTPStatus: http.StatusConflict}
}

func applyFolderPlacement(ctx context.Context, tx Store, user *auth.User, source, destination domain.Folder, review string) error {
	impact, err := tx.FolderImpact(ctx, source, user.ID)
	if err != nil {
		return err
	}
	total := impact.CanvasCount + impact.TrashCount
	if total == 0 && review == "" {
		return nil
	}
	if review == "" {
		return api.NewConflict("Review the affected canvases before changing visibility")
	}
	if review != impact.Review {
		return folderImpactConflict("The folder contents changed. Review the updated counts and try again.")
	}
	if impact.BlockedCount > 0 {
		return &api.AppError{Code: "FOLDER_PLACEMENT_UNAVAILABLE", Message: "This folder contains canvases that cannot be moved or shared in bulk.", HTTPStatus: http.StatusConflict}
	}
	if total == 0 {
		return nil
	}
	return tx.ApplyFolderPlacement(ctx, source, destination, user, total)
}
