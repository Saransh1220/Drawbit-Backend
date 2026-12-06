package application

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
)

func (s *Service) OpenTeam(ctx context.Context, actor, workspace, id string) (domain.TeamMetadata, json.RawMessage, error) {
	if !UUID(workspace) || !UUID(id) {
		return domain.TeamMetadata{}, nil, api.NewNotFound("Canvas")
	}
	meta, drawing, err := s.repo.OpenTeam(ctx, actor, workspace, id)
	if errors.Is(err, ErrMissing) {
		return domain.TeamMetadata{}, nil, api.NewNotFound("Canvas")
	}
	if err != nil {
		return domain.TeamMetadata{}, nil, err
	}
	payload, err := s.openPayload(drawing)
	return meta, payload, err
}

func (s *Service) ListTeam(ctx context.Context, actor, workspace, folder string, q domain.PageQuery) ([]domain.TeamMetadata, error) {
	if !UUID(workspace) || (folder != "" && !UUID(folder)) {
		return nil, api.NewNotFound("Workspace or folder")
	}
	items, err := s.repo.ListTeam(ctx, actor, workspace, folder, q)
	if errors.Is(err, ErrMissing) {
		return nil, api.NewNotFound("Workspace or folder")
	}
	return items, err
}
