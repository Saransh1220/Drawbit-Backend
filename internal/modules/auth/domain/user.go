package domain

import (
	"time"

	"github.com/drawbit/backend/internal/shared/credits"
)

// SubscriptionTier defines the tier of a user account.
type SubscriptionTier string

const (
	TierFree SubscriptionTier = "Free"
	TierPlus SubscriptionTier = "Plus"
	TierTeam SubscriptionTier = "Team"
)

// SubscriptionStatus defines the current billing state.
type SubscriptionStatus string

const (
	StatusInactive SubscriptionStatus = "inactive"
	StatusActive   SubscriptionStatus = "active"
	StatusTrialing SubscriptionStatus = "trialing"
	StatusPastDue  SubscriptionStatus = "past_due"
	StatusCanceled SubscriptionStatus = "canceled"
	StatusOnHold   SubscriptionStatus = "on_hold"
)

// User represents the core user account domain entity.
type User struct {
	ID                    string             `json:"id"`
	Email                 *string            `json:"email"`
	DisplayName           *string            `json:"displayName"`
	PasswordHash          *string            `json:"-"` // Never expose password hash in JSON
	AvatarURL             *string            `json:"avatarUrl"`
	IsAnonymous           bool               `json:"isAnonymous"`
	IsAdmin               bool               `json:"isAdmin"`
	SubscriptionTier      SubscriptionTier   `json:"subscriptionTier"`
	SubscriptionStatus    SubscriptionStatus `json:"subscriptionStatus"`
	DodoCustomerID        *string            `json:"dodoCustomerId,omitempty"`
	DodoSubscriptionID    *string            `json:"dodoSubscriptionId,omitempty"`
	DodoProductID         *string            `json:"dodoProductId,omitempty"`
	DodoCheckoutSessionID *string            `json:"dodoCheckoutSessionId,omitempty"`
	CancelAtPeriodEnd     bool               `json:"cancelAtPeriodEnd"`
	CurrentPeriodEnd      *time.Time         `json:"currentPeriodEnd,omitempty"`
	AICreditsRemaining    int                `json:"aiCreditsRemaining"`
	AICreditsLimit        int                `json:"aiCreditsLimit"`
	AICreditsResetMonth   *string            `json:"aiCreditsResetMonth,omitempty"`
	AICreditsNextResetAt  *time.Time         `json:"-"`
	AICreditsCycleAnchor  *time.Time         `json:"-"`
	AICreditsResetAt      *time.Time         `json:"aiCreditsResetAt,omitempty"`
	AICreditsUpdatedAt    *time.Time         `json:"aiCreditsUpdatedAt,omitempty"`
	AILastUsedAt          *time.Time         `json:"aiLastUsedAt,omitempty"`
	CreatedAt             time.Time          `json:"createdAt"`
	UpdatedAt             time.Time          `json:"updatedAt"`
}

// HasActivePlus reports whether the user's subscription grants Plus access.
func (u *User) HasActivePlus() bool {
	return u.SubscriptionTier == TierPlus &&
		(u.SubscriptionStatus == StatusActive || u.SubscriptionStatus == StatusTrialing)
}

// PopulateAICreditsResetAt sets the next UTC monthly reset timestamp for active Plus accounts.
// It returns nil when canceled at period end so the UI never promises a reset that will not happen.
func (u *User) PopulateAICreditsResetAt(now time.Time) {
	if u == nil {
		return
	}
	if u.IsAnonymous || !u.HasActivePlus() {
		u.AICreditsResetAt = nil
		return
	}
	u.AICreditsResetAt = credits.DisplayResetAt(u.AICreditsNextResetAt, u.AICreditsCycleAnchor, u.CancelAtPeriodEnd, now)
}

// RefreshToken represents a persisted session refresh token in the database.
type RefreshToken struct {
	ID        string    `json:"id"`
	UserID    string    `json:"userId"`
	TokenHash string    `json:"-"` // SHA-256 hash of the token string
	ExpiresAt time.Time `json:"expiresAt"`
	Revoked   bool      `json:"revoked"`
	CreatedAt time.Time `json:"createdAt"`
}

// IsExpired checks if the refresh token has expired.
func (rt *RefreshToken) IsExpired() bool {
	return time.Now().After(rt.ExpiresAt)
}

// IsValid checks if the token is active and unexpired.
func (rt *RefreshToken) IsValid() bool {
	return !rt.Revoked && !rt.IsExpired()
}
