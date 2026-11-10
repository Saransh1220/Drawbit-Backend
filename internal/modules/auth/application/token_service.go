package application

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/drawbit/backend/internal/modules/auth/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/golang-jwt/jwt/v5"
)

// CustomClaims defines the JWT claims payload structure.
type CustomClaims struct {
	UserID           string                  `json:"uid"`
	Email            string                  `json:"email,omitempty"`
	IsAnonymous      bool                    `json:"isAnonymous"`
	IsAdmin          bool                    `json:"isAdmin"`
	SubscriptionTier domain.SubscriptionTier `json:"subscriptionTier"`
	jwt.RegisteredClaims
}

// TokenService handles JWT generation, validation, and refresh token security.
type TokenService struct {
	secretKey       []byte
	issuer          string
	accessTokenTTL  time.Duration
	refreshTokenTTL time.Duration
}

// NewTokenService creates a new TokenService with the given secret and durations.
func NewTokenService(secretKey string, issuer string, accessTTL, refreshTTL time.Duration) *TokenService {
	return &TokenService{
		secretKey:       []byte(secretKey),
		issuer:          issuer,
		accessTokenTTL:  accessTTL,
		refreshTokenTTL: refreshTTL,
	}
}

// GenerateAccessToken signs a new short-lived JWT for the specified user.
func (s *TokenService) GenerateAccessToken(user *domain.User) (string, time.Time, error) {
	now := time.Now()
	expiresAt := now.Add(s.accessTokenTTL)

	email := ""
	if user.Email != nil {
		email = *user.Email
	}

	claims := CustomClaims{
		UserID:           user.ID,
		Email:            email,
		IsAnonymous:      user.IsAnonymous,
		IsAdmin:          user.IsAdmin,
		SubscriptionTier: user.SubscriptionTier,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    s.issuer,
			Subject:   user.ID,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tokenString, err := token.SignedString(s.secretKey)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("failed to sign access token: %w", err)
	}

	return tokenString, expiresAt, nil
}

// ValidateAccessToken parses and validates a signed JWT string.
func (s *TokenService) ValidateAccessToken(tokenString string) (*CustomClaims, error) {
	token, err := jwt.ParseWithClaims(tokenString, &CustomClaims{}, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return s.secretKey, nil
	})

	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return nil, appErrors.NewUnauthorized("access token has expired")
		}
		return nil, appErrors.NewUnauthorized("invalid access token signature")
	}

	claims, ok := token.Claims.(*CustomClaims)
	if !ok || !token.Valid {
		return nil, appErrors.NewUnauthorized("malformed access token claims")
	}

	return claims, nil
}

// GenerateRefreshToken creates a high-entropy 64-char hex token and its SHA-256 hash.
func (s *TokenService) GenerateRefreshToken() (rawToken string, tokenHash string, expiresAt time.Time, err error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", "", time.Time{}, fmt.Errorf("failed to read random bytes: %w", err)
	}

	rawToken = hex.EncodeToString(bytes)
	tokenHash = s.HashToken(rawToken)
	expiresAt = time.Now().Add(s.refreshTokenTTL)

	return rawToken, tokenHash, expiresAt, nil
}

// HashToken computes the SHA-256 hash of a raw token string for secure database lookup.
func (s *TokenService) HashToken(rawToken string) string {
	hash := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(hash[:])
}

// RefreshTokenTTL returns the configured refresh token duration.
func (s *TokenService) RefreshTokenTTL() time.Duration {
	return s.refreshTokenTTL
}
