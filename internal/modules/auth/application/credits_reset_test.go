package application

import (
	"context"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/auth/domain"
)

type stubUserRepo struct {
	user *domain.User
}

func (r stubUserRepo) FindByID(context.Context, string) (*domain.User, error)    { return r.user, nil }
func (r stubUserRepo) FindByEmail(context.Context, string) (*domain.User, error) { return r.user, nil }
func (r stubUserRepo) Create(context.Context, *domain.User) error                { return nil }
func (r stubUserRepo) Update(context.Context, *domain.User) error                { return nil }
func (r stubUserRepo) UpsertByEmail(context.Context, *domain.User) error         { return nil }
func (r stubUserRepo) FindOrCreateGoogleUser(context.Context, *domain.User, string, bool) (*domain.User, error) {
	return r.user, nil
}

func TestPopulateAICreditsResetAt(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	want := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name      string
		user      domain.User
		wantReset bool
	}{
		{"active plus", domain.User{SubscriptionTier: domain.TierPlus, SubscriptionStatus: domain.StatusActive}, true},
		{"trialing plus", domain.User{SubscriptionTier: domain.TierPlus, SubscriptionStatus: domain.StatusTrialing}, true},
		{"anonymous plus", domain.User{IsAnonymous: true, SubscriptionTier: domain.TierPlus, SubscriptionStatus: domain.StatusActive}, false},
		{"past due plus", domain.User{SubscriptionTier: domain.TierPlus, SubscriptionStatus: domain.StatusPastDue}, false},
		{"cancel at period end hides reset", domain.User{SubscriptionTier: domain.TierPlus, SubscriptionStatus: domain.StatusActive, CancelAtPeriodEnd: true}, false},
		{"free user", domain.User{SubscriptionTier: domain.TierFree, SubscriptionStatus: domain.StatusInactive}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := tc.user
			u.PopulateAICreditsResetAt(now)
			if tc.wantReset {
				if u.AICreditsResetAt == nil || !u.AICreditsResetAt.Equal(want) {
					t.Fatalf("got %v, want %v", u.AICreditsResetAt, want)
				}
			} else if u.AICreditsResetAt != nil {
				t.Fatalf("expected nil reset timestamp, got %v", u.AICreditsResetAt)
			}
		})
	}

	billingDate := time.Date(2027, 1, 25, 14, 0, 0, 0, time.UTC)
	billed := domain.User{
		SubscriptionTier:     domain.TierPlus,
		SubscriptionStatus:   domain.StatusActive,
		AICreditsNextResetAt: &billingDate,
		AICreditsCycleAnchor: &billingDate,
	}
	billed.PopulateAICreditsResetAt(now)
	if billed.AICreditsResetAt == nil || !billed.AICreditsResetAt.Equal(billingDate) {
		t.Fatalf("expected billing date %v, got %v", billingDate, billed.AICreditsResetAt)
	}

	svc := NewAuthService(stubUserRepo{
		user: &domain.User{
			ID:                 "plus-user",
			SubscriptionTier:   domain.TierPlus,
			SubscriptionStatus: domain.StatusActive,
		},
	}, nil, nil, nil)
	got, err := svc.GetUserProfile(t.Context(), "plus-user")
	if err != nil {
		t.Fatalf("GetUserProfile error: %v", err)
	}
	if got.AICreditsResetAt == nil || got.AICreditsResetAt.Day() != 1 || got.AICreditsResetAt.Location() != time.UTC {
		t.Fatalf("expected first of next UTC month from GetUserProfile, got %v", got.AICreditsResetAt)
	}
}
