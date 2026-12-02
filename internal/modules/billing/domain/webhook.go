package domain

import (
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
)

type SubscriptionEvent struct {
	ID             string                  `json:"-"`
	Digest         [32]byte                `json:"-"`
	Type           string                  `json:"type"`
	OccurredAt     time.Time               `json:"occurred_at"`
	SubscriptionID string                  `json:"subscription_id,omitempty"`
	CustomerID     string                  `json:"customer_id,omitempty"`
	Email          string                  `json:"-"`
	UserID         string                  `json:"user_id,omitempty"`
	CheckoutID     string                  `json:"checkout_session_id,omitempty"`
	ProductID      string                  `json:"product_id,omitempty"`
	Status         auth.SubscriptionStatus `json:"status,omitempty"`
	CancelAtEnd    *bool                   `json:"cancel_at_period_end,omitempty"`
	PeriodEnd      *time.Time              `json:"current_period_end,omitempty"`
}

type WebhookOutcome string

const (
	WebhookApplied    WebhookOutcome = "applied"
	WebhookIgnored    WebhookOutcome = "ignored"
	WebhookUnresolved WebhookOutcome = "unresolved"
	WebhookDuplicate  WebhookOutcome = "duplicate"
	WebhookCollision  WebhookOutcome = "collision"
)

// StatusRank resolves equal provider timestamps conservatively. A revocation wins
// over activation at the same instant. A later provider event can still recover access.
func (e SubscriptionEvent) StatusRank() int16 {
	switch e.Status {
	case auth.StatusCanceled:
		return 6
	case auth.StatusOnHold:
		return 5
	case auth.StatusPastDue:
		return 4
	case auth.StatusActive:
		return 3
	case auth.StatusTrialing:
		return 2
	default:
		return 1
	}
}

func (e SubscriptionEvent) GrantsPlus() bool {
	account := auth.User{SubscriptionTier: auth.TierPlus, SubscriptionStatus: e.Status}
	return account.HasActivePlus()
}
