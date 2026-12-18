package application

import (
	"context"
	"errors"

	api "github.com/drawbit/backend/pkg/errors"
)

func (s *Service) ListPrivateViewers(ctx context.Context, actor, workspace, canvas string) ([]string, error) {
	if !UUID(workspace) || !UUID(canvas) {
		return nil, api.NewNotFound("Private canvas")
	}
	viewers, err := s.repo.ListPrivateViewers(ctx, actor, workspace, canvas)
	if errors.Is(err, ErrMissing) {
		return nil, api.NewNotFound("Private canvas")
	}
	return viewers, err
}

func (s *Service) SetPrivateViewer(ctx context.Context, actor, workspace, canvas, member string, grant bool) error {
	if !UUID(workspace) || !UUID(canvas) || !UUID(member) || actor == member {
		return api.NewNotFound("Private canvas or workspace member")
	}
	err := s.repo.SetPrivateViewer(ctx, actor, workspace, canvas, member, grant)
	if errors.Is(err, ErrMissing) {
		return api.NewNotFound("Private canvas or workspace member")
	}
	return err
}
