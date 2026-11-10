package application

import (
	"context"
	"strings"

	"github.com/drawbit/backend/internal/modules/auth/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"golang.org/x/crypto/bcrypt"
)

// EmailPasswordAuthStrategy implements AuthStrategy for native email/password credentials.
type EmailPasswordAuthStrategy struct {
	userRepo domain.UserRepository
}

// NewEmailPasswordAuthStrategy constructs a new EmailPasswordAuthStrategy.
func NewEmailPasswordAuthStrategy(userRepo domain.UserRepository) *EmailPasswordAuthStrategy {
	return &EmailPasswordAuthStrategy{userRepo: userRepo}
}

func (s *EmailPasswordAuthStrategy) Provider() string {
	return "password"
}

func (s *EmailPasswordAuthStrategy) Authenticate(ctx context.Context, payload AuthPayload) (*domain.User, error) {
	email := strings.TrimSpace(strings.ToLower(payload.Email))
	if email == "" || payload.Password == "" {
		return nil, appErrors.NewBadRequest("email and password are required")
	}

	user, err := s.userRepo.FindByEmail(ctx, email)
	if err != nil {
		return nil, appErrors.NewInternal("database query error", err)
	}

	if user == nil || user.PasswordHash == nil || *user.PasswordHash == "" {
		// Use generic message to prevent user enumeration attacks
		return nil, appErrors.NewUnauthorized("invalid email or password")
	}

	if err := bcrypt.CompareHashAndPassword([]byte(*user.PasswordHash), []byte(payload.Password)); err != nil {
		return nil, appErrors.NewUnauthorized("invalid email or password")
	}

	return user, nil
}
