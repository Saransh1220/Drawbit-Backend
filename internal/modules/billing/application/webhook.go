package application

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/billing/domain"
)

var ErrWebhookPayload = errors.New("invalid webhook payload")

type WebhookStore interface {
	ProcessSubscriptionEvent(ctx context.Context, event domain.SubscriptionEvent, productID string, monthlyCredits int, now time.Time) (domain.WebhookOutcome, error)
}

type WebhookService struct {
	store          WebhookStore
	plusProductID  string
	monthlyCredits int
}

func NewWebhookService(store WebhookStore, productID string, monthlyCredits int) *WebhookService {
	return &WebhookService{store: store, plusProductID: productID, monthlyCredits: monthlyCredits}
}

// Handle accepts only a body whose signature has already been verified.
func (s *WebhookService) Handle(ctx context.Context, id string, body []byte, now time.Time) (domain.WebhookOutcome, error) {
	event, err := decodeSubscriptionEvent(id, body, now)
	if err != nil {
		return "", err
	}
	if event == nil {
		return domain.WebhookIgnored, nil
	}
	return s.store.ProcessSubscriptionEvent(ctx, *event, s.plusProductID, s.monthlyCredits, now)
}

func decodeSubscriptionEvent(id string, body []byte, now time.Time) (*domain.SubscriptionEvent, error) {
	var envelope struct {
		Type      string          `json:"type"`
		Timestamp time.Time       `json:"timestamp"`
		Data      json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil || envelope.Type == "" {
		return nil, ErrWebhookPayload
	}
	switch envelope.Type {
	case "subscription.active", "subscription.renewed", "subscription.updated",
		"subscription.plan_changed", "subscription.update_payment_method", "subscription.unpaused",
		"subscription.paused", "subscription.on_hold", "subscription.past_due",
		"subscription.failed", "subscription.cancelled", "subscription.expired":
	default:
		return nil, nil
	}
	if envelope.Timestamp.IsZero() || envelope.Timestamp.After(now.Add(5*time.Minute)) {
		return nil, ErrWebhookPayload
	}
	var payload struct {
		SubscriptionID string            `json:"subscription_id"`
		CheckoutID     string            `json:"checkout_session_id"`
		ProductID      string            `json:"product_id"`
		Status         string            `json:"status"`
		Metadata       map[string]string `json:"metadata"`
		CancelAtEnd    *bool             `json:"cancel_at_next_billing_date"`
		PeriodEnd      *time.Time        `json:"next_billing_date"`
		Customer       struct {
			ID    string `json:"customer_id"`
			Email string `json:"email"`
		} `json:"customer"`
	}
	if err := json.Unmarshal(envelope.Data, &payload); err != nil {
		return nil, ErrWebhookPayload
	}
	userID := payload.Metadata["drawbit_user_id"]
	if legacy := payload.Metadata["firebase_uid"]; legacy != "" {
		if userID != "" && userID != legacy {
			return nil, ErrWebhookPayload
		}
		userID = legacy
	}

	email := strings.ToLower(strings.TrimSpace(payload.Customer.Email))
	if !validProviderID(payload.SubscriptionID, 128) || !validProviderID(payload.ProductID, 128) ||
		!validProviderID(payload.Customer.ID, 128) || (userID != "" && !validProviderID(userID, 64)) ||
		(payload.CheckoutID != "" && !validProviderID(payload.CheckoutID, 128)) ||
		len(email) > 255 || strings.ContainsRune(email, 0) {
		return nil, ErrWebhookPayload
	}
	status := subscriptionStatus(envelope.Type, payload.Status)
	if status == "" {
		return nil, ErrWebhookPayload
	}
	return &domain.SubscriptionEvent{
		ID: id, Digest: sha256.Sum256(body), Type: envelope.Type, OccurredAt: envelope.Timestamp.UTC().Truncate(time.Microsecond),
		SubscriptionID: payload.SubscriptionID, CustomerID: payload.Customer.ID, Email: email, UserID: userID,
		CheckoutID: payload.CheckoutID, ProductID: payload.ProductID, Status: status,
		CancelAtEnd: payload.CancelAtEnd, PeriodEnd: payload.PeriodEnd,
	}, nil
}

func validProviderID(value string, limit int) bool {
	if value == "" || len(value) > limit {
		return false
	}
	for _, ch := range value {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_' || ch == '-') {
			return false
		}
	}
	return true
}

func subscriptionStatus(eventType, status string) auth.SubscriptionStatus {
	switch eventType {
	case "subscription.cancelled", "subscription.expired":
		return auth.StatusCanceled
	case "subscription.paused", "subscription.on_hold":
		return auth.StatusOnHold
	case "subscription.failed", "subscription.past_due":
		return auth.StatusPastDue
	}
	switch status {
	case "pending", "inactive":
		return auth.StatusInactive
	case "active":
		return auth.StatusActive
	case "trialing":
		return auth.StatusTrialing
	case "paused", "on_hold":
		return auth.StatusOnHold
	case "past_due", "failed":
		return auth.StatusPastDue
	case "cancelled", "canceled", "expired":
		return auth.StatusCanceled
	default:
		return ""
	}
}
