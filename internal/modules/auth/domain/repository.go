package domain

import (
	"context"
)

// UserRepository defines the persistence contract for User entities.
type UserRepository interface {
	FindByID(ctx context.Context, id string) (*User, error)
	FindByEmail(ctx context.Context, email string) (*User, error)
	Create(ctx context.Context, user *User) error
	Update(ctx context.Context, user *User) error
	UpsertByEmail(ctx context.Context, user *User) error
}

// AdminRepository manages admin entitlement checks and updates for non-anonymous accounts.
type AdminRepository interface {
	SetAdminByEmail(ctx context.Context, email string, isAdmin bool) (found bool, isAnonymous bool, err error)
	ListAdmins(ctx context.Context) ([]*User, error)
}

// RefreshTokenRepository defines the persistence contract for RefreshToken entities.
type RefreshTokenRepository interface {
	Create(ctx context.Context, token *RefreshToken) error
	FindByTokenHash(ctx context.Context, tokenHash string) (*RefreshToken, error)
	Consume(ctx context.Context, id string) (bool, error)
	Revoke(ctx context.Context, id string) error
	RevokeAllForUser(ctx context.Context, userID string) error
}
