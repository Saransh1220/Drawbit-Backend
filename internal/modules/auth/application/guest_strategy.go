package application

import (
	"context"
	"time"

	"github.com/drawbit/backend/internal/modules/auth/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
)

// GuestAuthStrategy implements AuthStrategy for ephemeral anonymous sessions.
type GuestAuthStrategy struct {
	userRepo domain.UserRepository
}

// NewGuestAuthStrategy creates a new GuestAuthStrategy instance.
func NewGuestAuthStrategy(userRepo domain.UserRepository) *GuestAuthStrategy {
	return &GuestAuthStrategy{userRepo: userRepo}
}

func (s *GuestAuthStrategy) Provider() string {
	return "guest"
}

func (s *GuestAuthStrategy) Authenticate(ctx context.Context, payload AuthPayload) (*domain.User, error) {
	now := time.Now()

	// If client supplied an existing guest ID, verify if it's still a valid anonymous user
	if payload.GuestID != "" {
		existing, err := s.userRepo.FindByID(ctx, payload.GuestID)
		if err == nil && existing != nil && existing.IsAnonymous {
			return existing, nil
		}
	}

	name := "Guest"
	if payload.DisplayName != "" {
		name = payload.DisplayName
	}

	guestUser := &domain.User{
		ID:                 uuid.NewString(),
		Email:              nil,
		DisplayName:        &name,
		AvatarURL:          nil,
		IsAnonymous:        true,
		IsAdmin:            false,
		SubscriptionTier:   domain.TierFree,
		SubscriptionStatus: domain.StatusInactive,
		AICreditsRemaining: 5,
		AICreditsLimit:     5,
		CreatedAt:          now,
		UpdatedAt:          now,
	}

	if err := s.userRepo.Create(ctx, guestUser); err != nil {
		return nil, appErrors.NewInternal("failed to create guest session", err)
	}

	return guestUser, nil
}
