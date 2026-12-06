package application

import (
	"context"

	"github.com/drawbit/backend/internal/modules/workspace/domain"
)

func (s *Service) Activities(ctx context.Context, actor, id string, after domain.ActivityPosition, limit int) ([]domain.Activity, error) {
	if _, err := account(ctx, s.store, actor, false); err != nil {
		return nil, err
	}
	items, err := s.store.Activities(ctx, actor, id, after, limit)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		// Distinguish an exhausted feed from a missing or inaccessible workspace.
		if _, err := s.store.Workspace(ctx, actor, id, false); err != nil {
			return nil, err
		}
		return []domain.Activity{}, nil
	}
	return items, nil
}
