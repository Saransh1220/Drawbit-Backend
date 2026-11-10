package application

import (
	"context"
	"testing"

	"github.com/drawbit/backend/internal/modules/auth/domain"
)

type mockStrategy struct {
	provider string
}

func (m *mockStrategy) Provider() string {
	return m.provider
}

func (m *mockStrategy) Authenticate(ctx context.Context, payload AuthPayload) (*domain.User, error) {
	name := "Mock User"
	return &domain.User{
		ID:          "mock_id",
		DisplayName: &name,
	}, nil
}

func TestStrategyFactory(t *testing.T) {
	mockGoogle := &mockStrategy{provider: "google"}
	mockGuest := &mockStrategy{provider: "guest"}

	factory := NewStrategyFactory(mockGoogle, mockGuest)

	s, err := factory.Get("google")
	if err != nil {
		t.Fatalf("expected google strategy, got error: %v", err)
	}
	if s.Provider() != "google" {
		t.Errorf("expected provider google, got %s", s.Provider())
	}

	s, err = factory.Get("guest")
	if err != nil {
		t.Fatalf("expected guest strategy, got error: %v", err)
	}
	if s.Provider() != "guest" {
		t.Errorf("expected provider guest, got %s", s.Provider())
	}

	_, err = factory.Get("unsupported_provider")
	if err == nil {
		t.Fatal("expected error for unsupported provider, got nil")
	}
}
