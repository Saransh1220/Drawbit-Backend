package application

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/drawbit/backend/internal/modules/auth/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
)

type googleUserRepository interface {
	FindOrCreateGoogleUser(ctx context.Context, user *domain.User, subject string, allowLegacyMatch bool) (*domain.User, error)
}

// GoogleAuthStrategy verifies Google ID tokens and resolves the corresponding Drawbit account.
type GoogleAuthStrategy struct {
	userRepo googleUserRepository
	verifier *oidc.IDTokenVerifier
}

func NewGoogleAuthStrategy(userRepo googleUserRepository, googleClientID string) *GoogleAuthStrategy {
	strategy := &GoogleAuthStrategy{userRepo: userRepo}
	if googleClientID = strings.TrimSpace(googleClientID); googleClientID != "" {
		ctx := oidc.ClientContext(context.Background(), &http.Client{Timeout: 10 * time.Second})
		keys := oidc.NewRemoteKeySet(ctx, "https://www.googleapis.com/oauth2/v3/certs")
		strategy.verifier = oidc.NewVerifier("https://accounts.google.com", keys, &oidc.Config{ClientID: googleClientID})
	}
	return strategy
}

func (s *GoogleAuthStrategy) Provider() string {
	return "google"
}

func (s *GoogleAuthStrategy) Authenticate(ctx context.Context, payload AuthPayload) (*domain.User, error) {
	if s.verifier == nil {
		return nil, appErrors.NewForbidden("Google sign-in is unavailable. Sign in with email or continue as a guest.")
	}
	if payload.IDToken == "" {
		return nil, appErrors.NewBadRequest("google id_token is required")
	}

	verifiedToken, err := s.verifier.Verify(ctx, payload.IDToken)
	if err != nil {
		return nil, appErrors.NewUnauthorized("Google sign-in could not be verified. Please try again.")
	}

	var claims struct {
		Email         string  `json:"email"`
		EmailVerified bool    `json:"email_verified"`
		HostedDomain  string  `json:"hd"`
		Name          *string `json:"name"`
		Picture       *string `json:"picture"`
	}
	if err := verifiedToken.Claims(&claims); err != nil {
		return nil, appErrors.NewUnauthorized("Google sign-in could not be verified. Please try again.")
	}

	email := strings.ToLower(strings.TrimSpace(claims.Email))
	if verifiedToken.Subject == "" || email == "" || !claims.EmailVerified {
		return nil, appErrors.NewUnauthorized("Google sign-in requires a verified email address.")
	}

	// Only authoritative Google email claims can recover a legacy account without a bound subject.
	allowLegacyMatch := strings.HasSuffix(email, "@gmail.com") || claims.HostedDomain != ""
	now := time.Now()
	user, err := s.userRepo.FindOrCreateGoogleUser(ctx, &domain.User{
		ID:                 uuid.NewString(),
		Email:              &email,
		DisplayName:        claims.Name,
		AvatarURL:          claims.Picture,
		SubscriptionTier:   domain.TierFree,
		SubscriptionStatus: domain.StatusInactive,
		AICreditsRemaining: 10,
		AICreditsLimit:     10,
		CreatedAt:          now,
		UpdatedAt:          now,
	}, verifiedToken.Subject, allowLegacyMatch)
	if err != nil {
		return nil, appErrors.NewInternal("failed to resolve Google account", err)
	}
	if user == nil {
		return nil, appErrors.NewConflict("This email belongs to an existing Drawbit account. Use its original sign-in method.")
	}
	return user, nil
}
