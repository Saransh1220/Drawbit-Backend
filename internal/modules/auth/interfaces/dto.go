package interfaces

import (
	"time"

	"github.com/drawbit/backend/internal/modules/auth/domain"
)

// GoogleAuthRequest represents payload for Google OAuth2 login.
type GoogleAuthRequest struct {
	IDToken string `json:"idToken"`
}

// GuestAuthRequest represents payload for anonymous guest session initialization.
type GuestAuthRequest struct {
	GuestID     string `json:"guestId,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
}

// RegisterRequest represents payload for native email/password registration.
type RegisterRequest struct {
	Email       string `json:"email"`
	Password    string `json:"password"`
	DisplayName string `json:"displayName,omitempty"`
}

// LoginRequest represents payload for native email/password login.
type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// RefreshTokenRequest represents payload for renewing an access token.
type RefreshTokenRequest struct {
	RefreshToken string `json:"refreshToken,omitempty"`
}

// AuthResponse wraps the user profile and session token pair.
type AuthResponse struct {
	User         *domain.User `json:"user"`
	AccessToken  string       `json:"accessToken"`
	RefreshToken string       `json:"refreshToken"`
	ExpiresAt    time.Time    `json:"expiresAt"`
}
