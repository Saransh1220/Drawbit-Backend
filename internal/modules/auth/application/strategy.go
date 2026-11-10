package application

import (
	"context"
	"fmt"

	"github.com/drawbit/backend/internal/modules/auth/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
)

// AuthPayload encapsulates provider-specific authentication inputs.
type AuthPayload struct {
	IDToken     string // Google OAuth2 ID Token
	GuestID     string // Optional existing anonymous user ID
	DisplayName string // Optional guest or user display name
	Email       string // Email for native authentication
	Password    string // Plaintext password for native authentication
}

// AuthStrategy defines the contract for an interchangeable authentication mechanism.
// (Strategy Pattern)
type AuthStrategy interface {
	Provider() string
	Authenticate(ctx context.Context, payload AuthPayload) (*domain.User, error)
}

// StrategyFactory resolves and supplies the appropriate AuthStrategy at runtime.
// (Factory Pattern)
type StrategyFactory struct {
	strategies map[string]AuthStrategy
}

// NewStrategyFactory creates a StrategyFactory registered with the provided strategies.
func NewStrategyFactory(strategies ...AuthStrategy) *StrategyFactory {
	m := make(map[string]AuthStrategy)
	for _, s := range strategies {
		m[s.Provider()] = s
	}
	return &StrategyFactory{strategies: m}
}

// Get returns the registered AuthStrategy for the given provider.
func (f *StrategyFactory) Get(provider string) (AuthStrategy, error) {
	strategy, ok := f.strategies[provider]
	if !ok {
		return nil, appErrors.NewBadRequest(fmt.Sprintf("unsupported authentication provider: %s", provider))
	}
	return strategy, nil
}
