package application

import (
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/auth/domain"
)

func TestTokenService_GenerateAndValidateAccessToken(t *testing.T) {
	secret := "test-super-secret-key-for-unit-testing"
	issuer := "drawbit-test"
	accessTTL := 5 * time.Minute
	refreshTTL := 24 * time.Hour

	svc := NewTokenService(secret, issuer, accessTTL, refreshTTL)

	email := "test@example.com"
	user := &domain.User{
		ID:               "usr_12345",
		Email:            &email,
		IsAnonymous:      false,
		IsAdmin:          true,
		SubscriptionTier: domain.TierPlus,
	}

	token, expiresAt, err := svc.GenerateAccessToken(user)
	if err != nil {
		t.Fatalf("unexpected error generating token: %v", err)
	}

	if token == "" {
		t.Fatal("expected non-empty token")
	}

	if expiresAt.Before(time.Now()) {
		t.Fatal("token should expire in the future")
	}

	// Validate token
	claims, err := svc.ValidateAccessToken(token)
	if err != nil {
		t.Fatalf("unexpected error validating token: %v", err)
	}

	if claims.UserID != user.ID {
		t.Errorf("expected UserID %s, got %s", user.ID, claims.UserID)
	}
	if claims.Email != email {
		t.Errorf("expected Email %s, got %s", email, claims.Email)
	}
	if !claims.IsAdmin {
		t.Error("expected IsAdmin to be true")
	}
	if claims.SubscriptionTier != domain.TierPlus {
		t.Errorf("expected TierPlus, got %s", claims.SubscriptionTier)
	}
}

func TestTokenService_ExpiredToken(t *testing.T) {
	secret := "test-super-secret-key-for-unit-testing"
	issuer := "drawbit-test"
	accessTTL := -1 * time.Minute // Expired immediately
	refreshTTL := 24 * time.Hour

	svc := NewTokenService(secret, issuer, accessTTL, refreshTTL)

	user := &domain.User{
		ID:               "usr_expired",
		IsAnonymous:      true,
		SubscriptionTier: domain.TierFree,
	}

	token, _, err := svc.GenerateAccessToken(user)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	_, err = svc.ValidateAccessToken(token)
	if err == nil {
		t.Fatal("expected error validating expired token, got nil")
	}
}

func TestTokenService_RefreshToken(t *testing.T) {
	secret := "test-secret"
	svc := NewTokenService(secret, "test", 15*time.Minute, 30*24*time.Hour)

	rawToken, tokenHash, expiresAt, err := svc.GenerateRefreshToken()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(rawToken) != 64 {
		t.Errorf("expected 64-char hex token, got length %d", len(rawToken))
	}

	if len(tokenHash) != 64 {
		t.Errorf("expected 64-char sha256 hash, got length %d", len(tokenHash))
	}

	expectedHash := svc.HashToken(rawToken)
	if tokenHash != expectedHash {
		t.Errorf("expected hash %s, got %s", expectedHash, tokenHash)
	}

	if expiresAt.Before(time.Now()) {
		t.Error("refresh token should expire in future")
	}
}
