package application

import (
	"context"
	"testing"

	"github.com/drawbit/backend/internal/modules/auth/domain"
	"golang.org/x/crypto/bcrypt"
)

type mockUserRepo struct {
	users map[string]*domain.User
}

func newMockUserRepo() *mockUserRepo {
	return &mockUserRepo{users: make(map[string]*domain.User)}
}

func (m *mockUserRepo) FindByID(ctx context.Context, id string) (*domain.User, error) {
	return m.users[id], nil
}

func (m *mockUserRepo) FindByEmail(ctx context.Context, email string) (*domain.User, error) {
	for _, u := range m.users {
		if u.Email != nil && *u.Email == email {
			return u, nil
		}
	}
	return nil, nil
}

func (m *mockUserRepo) Create(ctx context.Context, user *domain.User) error {
	m.users[user.ID] = user
	return nil
}

func (m *mockUserRepo) Update(ctx context.Context, user *domain.User) error {
	m.users[user.ID] = user
	return nil
}

func (m *mockUserRepo) UpsertByEmail(ctx context.Context, user *domain.User) error {
	m.users[user.ID] = user
	return nil
}

func TestEmailPasswordAuthStrategy(t *testing.T) {
	repo := newMockUserRepo()
	strat := NewEmailPasswordAuthStrategy(repo)

	password := "correct_password_123"
	hashBytes, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	hashStr := string(hashBytes)
	email := "alice@example.com"

	user := &domain.User{
		ID:           "usr_alice",
		Email:        &email,
		PasswordHash: &hashStr,
	}
	_ = repo.Create(context.Background(), user)

	// Valid login
	res, err := strat.Authenticate(context.Background(), AuthPayload{
		Email:    email,
		Password: password,
	})
	if err != nil {
		t.Fatalf("unexpected error on valid login: %v", err)
	}
	if res.ID != user.ID {
		t.Errorf("expected user ID %s, got %s", user.ID, res.ID)
	}

	// Invalid password
	_, err = strat.Authenticate(context.Background(), AuthPayload{
		Email:    email,
		Password: "wrong_password",
	})
	if err == nil {
		t.Fatal("expected error on invalid password, got nil")
	}

	// Non-existent user
	_, err = strat.Authenticate(context.Background(), AuthPayload{
		Email:    "nobody@example.com",
		Password: password,
	})
	if err == nil {
		t.Fatal("expected error on non-existent email, got nil")
	}
}
