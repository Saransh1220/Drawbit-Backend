package application

import (
	"context"
	"strings"
	"time"

	"github.com/drawbit/backend/internal/modules/auth/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// AuthResult represents the bundle returned upon successful login or token refresh.
type AuthResult struct {
	User         *domain.User `json:"user"`
	AccessToken  string       `json:"accessToken"`
	RefreshToken string       `json:"refreshToken"`
	ExpiresAt    time.Time    `json:"expiresAt"`
}

// AuthService orchestrates user authentication, session rotation, and lifecycle.
type AuthService struct {
	userRepo        domain.UserRepository
	tokenRepo       domain.RefreshTokenRepository
	strategyFactory *StrategyFactory
	tokenService    *TokenService
}

// NewAuthService constructs a new AuthService with all injected dependencies (Dependency Inversion).
func NewAuthService(
	userRepo domain.UserRepository,
	tokenRepo domain.RefreshTokenRepository,
	strategyFactory *StrategyFactory,
	tokenService *TokenService,
) *AuthService {
	return &AuthService{
		userRepo:        userRepo,
		tokenRepo:       tokenRepo,
		strategyFactory: strategyFactory,
		tokenService:    tokenService,
	}
}

// Register creates a new native user account with an email and hashed password.
func (s *AuthService) Register(ctx context.Context, email, password, displayName string) (*AuthResult, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	if email == "" || !strings.Contains(email, "@") {
		return nil, appErrors.NewBadRequest("a valid email address is required")
	}
	if len(password) < 6 {
		return nil, appErrors.NewBadRequest("password must be at least 6 characters long")
	}

	existing, err := s.userRepo.FindByEmail(ctx, email)
	if err != nil {
		return nil, appErrors.NewInternal("database query error", err)
	}
	if existing != nil {
		return nil, appErrors.NewConflict("an account with this email already exists")
	}

	hashBytes, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, appErrors.NewInternal("failed to hash password", err)
	}
	hashStr := string(hashBytes)

	name := displayName
	if name == "" {
		name = strings.Split(email, "@")[0]
	}

	now := time.Now()
	newUser := &domain.User{
		ID:                 uuid.NewString(),
		Email:              &email,
		DisplayName:        &name,
		PasswordHash:       &hashStr,
		AvatarURL:          nil,
		IsAnonymous:        false,
		IsAdmin:            false,
		SubscriptionTier:   domain.TierFree,
		SubscriptionStatus: domain.StatusInactive,
		AICreditsRemaining: 10,
		AICreditsLimit:     10,
		CreatedAt:          now,
		UpdatedAt:          now,
	}

	if err := s.userRepo.Create(ctx, newUser); err != nil {
		return nil, appErrors.NewInternal("failed to create user record", err)
	}

	return s.createSession(ctx, newUser)
}

// Authenticate executes the requested provider strategy and establishes a fresh session.
func (s *AuthService) Authenticate(ctx context.Context, provider string, payload AuthPayload) (*AuthResult, error) {
	strategy, err := s.strategyFactory.Get(provider)
	if err != nil {
		return nil, err
	}

	user, err := strategy.Authenticate(ctx, payload)
	if err != nil {
		return nil, err
	}

	return s.createSession(ctx, user)
}

// RefreshToken executes secure refresh token rotation.
func (s *AuthService) RefreshToken(ctx context.Context, rawRefreshToken string) (*AuthResult, error) {
	if rawRefreshToken == "" {
		return nil, appErrors.NewUnauthorized("refresh token is required")
	}

	tokenHash := s.tokenService.HashToken(rawRefreshToken)
	storedToken, err := s.tokenRepo.FindByTokenHash(ctx, tokenHash)
	if err != nil || storedToken == nil {
		return nil, appErrors.NewUnauthorized("invalid or non-existent refresh token")
	}

	if !storedToken.IsValid() {
		return nil, appErrors.NewUnauthorized("refresh token has expired or been revoked")
	}

	// Fetch user details
	user, err := s.userRepo.FindByID(ctx, storedToken.UserID)
	if err != nil || user == nil {
		return nil, appErrors.NewUnauthorized("user account not found")
	}

	// Only one request can exchange a given refresh token, even across processes.
	consumed, err := s.tokenRepo.Consume(ctx, storedToken.ID)
	if err != nil {
		return nil, err
	}
	if !consumed {
		return nil, appErrors.NewUnauthorized("refresh token has expired or been revoked")
	}

	return s.createSession(ctx, user)
}

// Logout revokes the given refresh token.
func (s *AuthService) Logout(ctx context.Context, rawRefreshToken string) error {
	if rawRefreshToken == "" {
		return nil
	}

	tokenHash := s.tokenService.HashToken(rawRefreshToken)
	storedToken, err := s.tokenRepo.FindByTokenHash(ctx, tokenHash)
	if err != nil || storedToken == nil {
		return nil // Graceful no-op if token doesn't exist
	}

	return s.tokenRepo.Revoke(ctx, storedToken.ID)
}

// GetUserProfile retrieves the current user by ID.
func (s *AuthService) GetUserProfile(ctx context.Context, userID string) (*domain.User, error) {
	user, err := s.userRepo.FindByID(ctx, userID)
	if err != nil || user == nil {
		return nil, appErrors.NewNotFound("user")
	}
	user.PopulateAICreditsResetAt(time.Now().UTC())
	return user, nil
}

// Helper to create an access token and refresh token record.
func (s *AuthService) createSession(ctx context.Context, user *domain.User) (*AuthResult, error) {
	user.PopulateAICreditsResetAt(time.Now().UTC())
	accessToken, expiresAt, err := s.tokenService.GenerateAccessToken(user)
	if err != nil {
		return nil, appErrors.NewInternal("failed to issue access token", err)
	}

	rawRefreshToken, tokenHash, refreshExpiresAt, err := s.tokenService.GenerateRefreshToken()
	if err != nil {
		return nil, appErrors.NewInternal("failed to generate refresh token", err)
	}

	refreshTokenRecord := &domain.RefreshToken{
		ID:        uuid.NewString(),
		UserID:    user.ID,
		TokenHash: tokenHash,
		ExpiresAt: refreshExpiresAt,
		Revoked:   false,
		CreatedAt: time.Now(),
	}

	if err := s.tokenRepo.Create(ctx, refreshTokenRecord); err != nil {
		return nil, appErrors.NewInternal("failed to store refresh session", err)
	}

	return &AuthResult{
		User:         user,
		AccessToken:  accessToken,
		RefreshToken: rawRefreshToken,
		ExpiresAt:    expiresAt,
	}, nil
}
