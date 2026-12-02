package application

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"os"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/auth/infrastructure"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const testGoogleClientID = "drawbit-test-client"

func googleTestVerifier(t *testing.T) (*oidc.IDTokenVerifier, func(jwt.MapClaims) string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keys := &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&key.PublicKey}}
	verifier := oidc.NewVerifier("https://accounts.google.com", keys, &oidc.Config{ClientID: testGoogleClientID})
	return verifier, func(overrides jwt.MapClaims) string {
		t.Helper()
		claims := jwt.MapClaims{
			"iss": "https://accounts.google.com", "aud": testGoogleClientID,
			"exp": time.Now().Add(time.Hour).Unix(), "sub": "google-subject",
			"email": "user@gmail.com", "email_verified": true,
		}
		for name, value := range overrides {
			claims[name] = value
		}
		token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
}

func TestGoogleAuthenticationRejectsUntrustedTokens(t *testing.T) {
	verifier, sign := googleTestVerifier(t)
	for _, tt := range []struct {
		name      string
		overrides jwt.MapClaims
	}{
		{"wrong audience", jwt.MapClaims{"aud": "other-client"}},
		{"wrong issuer", jwt.MapClaims{"iss": "https://example.com"}},
		{"expired", jwt.MapClaims{"exp": time.Now().Add(-time.Hour).Unix()}},
		{"unverified email", jwt.MapClaims{"email_verified": false}},
		{"missing subject", jwt.MapClaims{"sub": ""}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			strategy := &GoogleAuthStrategy{verifier: verifier}
			_, err := strategy.Authenticate(t.Context(), AuthPayload{IDToken: sign(tt.overrides)})
			if err, ok := err.(*appErrors.AppError); !ok || err.Code != appErrors.ErrCodeUnauthorized {
				t.Fatalf("wanted unauthorized, got %v", err)
			}
		})
	}

	_, err := NewGoogleAuthStrategy(nil, " ").Authenticate(t.Context(), AuthPayload{IDToken: sign(nil)})
	if err, ok := err.(*appErrors.AppError); !ok || err.Code != appErrors.ErrCodeForbidden {
		t.Fatalf("wanted forbidden without a client ID, got %v", err)
	}
}

func TestGoogleAuthenticationWithPostgres(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	dbURL := os.Getenv("DRAWBIT_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("set DRAWBIT_TEST_DATABASE_URL to a migrated test database")
	}
	pool, err := pgxpool.New(t.Context(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repo := infrastructure.NewPostgresUserRepository(pool)
	verifier, sign := googleTestVerifier(t)
	strategy := &GoogleAuthStrategy{userRepo: repo, verifier: verifier}
	suffix := uuid.NewString()
	subject, email := suffix, suffix+"@gmail.com"
	passwordEmail := "password-" + email
	legacyEmail := "legacy-" + email
	defer func() {
		if _, err := pool.Exec(context.Background(), "DELETE FROM users WHERE email IN ($1, $2, $3)", email, passwordEmail, legacyEmail); err != nil {
			t.Errorf("clean up test users: %v", err)
		}
	}()

	first, err := strategy.Authenticate(t.Context(), AuthPayload{IDToken: sign(jwt.MapClaims{
		"sub": subject, "email": email, "name": "First name",
	})})
	if err != nil || first == nil || first.DisplayName == nil || *first.DisplayName != "First name" {
		t.Fatalf("wanted a new user with Google profile, got %v (%v)", first, err)
	}
	edited := "Edited name"
	first.DisplayName = &edited
	if err := repo.Update(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	returning, err := strategy.Authenticate(t.Context(), AuthPayload{IDToken: sign(jwt.MapClaims{
		"sub": subject, "email": "changed-" + email, "name": "Changed Google name", "picture": "https://example.com/avatar",
	})})
	if err != nil || returning == nil || returning.ID != first.ID ||
		returning.DisplayName == nil || *returning.DisplayName != edited ||
		returning.AvatarURL == nil || *returning.AvatarURL != "https://example.com/avatar" {
		t.Fatalf("wanted the same user with the edited name and a filled-in avatar, got %v (%v)", returning, err)
	}
	again, err := strategy.Authenticate(t.Context(), AuthPayload{IDToken: sign(jwt.MapClaims{
		"sub": subject, "email": email, "picture": "https://example.com/another-avatar",
	})})
	if err != nil || again == nil || again.AvatarURL == nil || *again.AvatarURL != *returning.AvatarURL {
		t.Fatalf("wanted the existing avatar to be preserved, got %v (%v)", again, err)
	}

	legacyName := "Legacy display name"
	legacyID := uuid.NewString()
	now := time.Now()
	err = repo.Create(t.Context(), &domain.User{
		ID: legacyID, Email: &legacyEmail, DisplayName: &legacyName,
		SubscriptionTier: domain.TierFree, SubscriptionStatus: domain.StatusInactive,
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := strategy.Authenticate(t.Context(), AuthPayload{IDToken: sign(jwt.MapClaims{
		"sub": "legacy-" + subject, "email": legacyEmail, "name": "Google display name",
	})})
	if err != nil || legacy == nil || legacy.ID != legacyID || legacy.DisplayName == nil || *legacy.DisplayName != legacyName {
		t.Fatalf("wanted a legacy account to keep its ID and name, got %v (%v)", legacy, err)
	}

	passwordHash := "existing-hash"
	err = repo.Create(t.Context(), &domain.User{
		ID: uuid.NewString(), Email: &passwordEmail, PasswordHash: &passwordHash,
		SubscriptionTier: domain.TierFree, SubscriptionStatus: domain.StatusInactive,
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = strategy.Authenticate(t.Context(), AuthPayload{IDToken: sign(jwt.MapClaims{
		"sub": "password-" + subject, "email": passwordEmail,
	})})
	if err, ok := err.(*appErrors.AppError); !ok || err.Code != appErrors.ErrCodeConflict {
		t.Fatalf("wanted account conflict for a password sign-in, got %v", err)
	}
}
