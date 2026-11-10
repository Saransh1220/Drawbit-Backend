package application

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/drawbit/backend/internal/modules/auth/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
)

// GoogleTokenInfo represents the payload returned by Google's tokeninfo API.
type GoogleTokenInfo struct {
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified string `json:"email_verified"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
	Audience      string `json:"aud"`
	Error         string `json:"error_description"`
}

// GoogleAuthStrategy implements AuthStrategy for Google OAuth2 ID tokens.
type GoogleAuthStrategy struct {
	userRepo       domain.UserRepository
	googleClientID string
	httpClient     *http.Client
}

// NewGoogleAuthStrategy creates a new GoogleAuthStrategy instance.
func NewGoogleAuthStrategy(userRepo domain.UserRepository, googleClientID string) *GoogleAuthStrategy {
	return &GoogleAuthStrategy{
		userRepo:       userRepo,
		googleClientID: googleClientID,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

func (s *GoogleAuthStrategy) Provider() string {
	return "google"
}

func (s *GoogleAuthStrategy) Authenticate(ctx context.Context, payload AuthPayload) (*domain.User, error) {
	if payload.IDToken == "" {
		return nil, appErrors.NewBadRequest("google id_token is required")
	}

	// Verify token with Google's tokeninfo API
	reqURL := fmt.Sprintf("https://oauth2.googleapis.com/tokeninfo?id_token=%s", payload.IDToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, appErrors.NewInternal("failed to create google verification request", err)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, appErrors.NewInternal("failed to reach google token verification service", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, appErrors.NewUnauthorized("invalid or expired google id_token")
	}

	var tokenInfo GoogleTokenInfo
	if err := json.NewDecoder(resp.Body).Decode(&tokenInfo); err != nil {
		return nil, appErrors.NewInternal("failed to parse google token response", err)
	}

	if tokenInfo.Email == "" || tokenInfo.EmailVerified != "true" {
		return nil, appErrors.NewUnauthorized("google account email is missing or unverified")
	}

	// Verify audience if GoogleClientID is configured
	if s.googleClientID != "" && tokenInfo.Audience != s.googleClientID {
		return nil, appErrors.NewUnauthorized("google id_token audience mismatch")
	}

	// Check if user already exists
	existingUser, err := s.userRepo.FindByEmail(ctx, tokenInfo.Email)
	if err != nil {
		return nil, appErrors.NewInternal("failed to query user by email", err)
	}

	now := time.Now()

	if existingUser != nil {
		// Update profile info
		existingUser.DisplayName = &tokenInfo.Name
		existingUser.AvatarURL = &tokenInfo.Picture
		existingUser.IsAnonymous = false
		existingUser.UpdatedAt = now

		if err := s.userRepo.Update(ctx, existingUser); err != nil {
			return nil, appErrors.NewInternal("failed to update user profile", err)
		}
		return existingUser, nil
	}

	// Create new user
	newUser := &domain.User{
		ID:                 uuid.NewString(),
		Email:              &tokenInfo.Email,
		DisplayName:        &tokenInfo.Name,
		AvatarURL:          &tokenInfo.Picture,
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
		return nil, appErrors.NewInternal("failed to create new user record", err)
	}

	return newUser, nil
}
