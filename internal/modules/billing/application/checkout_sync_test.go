package application

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/billing/domain"
)

type checkoutReaderFunc func(context.Context, string) (domain.CheckoutResult, error)

func (f checkoutReaderFunc) ReadCheckout(ctx context.Context, sessionID string) (domain.CheckoutResult, error) {
	return f(ctx, sessionID)
}

type checkoutReconcilerFunc func(context.Context, domain.SubscriptionEvent, string, int, time.Time) error

func (f checkoutReconcilerFunc) ReconcileCheckout(ctx context.Context, event domain.SubscriptionEvent, productID string, credits int, now time.Time) error {
	return f(ctx, event, productID, credits, now)
}

func TestCheckoutSyncUsesOnlyTheAccountCheckoutAndOwnedProduct(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name, checkoutID, subscriptionID string
		change                           func(*auth.User, *domain.SubscriptionEvent)
		readError                        error
		paymentState                     domain.CheckoutState
		wantState                        domain.CheckoutState
		wantHTTP                         int
		wantRead, wantWrite              bool
	}{
		{name: "valid payment", subscriptionID: "sub_1", wantState: domain.CheckoutActive, wantRead: true, wantWrite: true},
		{name: "invalid checkout id", checkoutID: "../other", wantHTTP: http.StatusBadRequest},
		{name: "checkout belongs to another account", checkoutID: "cks_other", wantHTTP: http.StatusNotFound},
		{name: "mismatched redirect subscription", subscriptionID: "sub_other", wantHTTP: http.StatusNotFound, wantRead: true},
		{name: "guest", change: func(u *auth.User, _ *domain.SubscriptionEvent) { u.IsAnonymous = true }, wantHTTP: http.StatusForbidden},
		{name: "different product", change: func(_ *auth.User, e *domain.SubscriptionEvent) { e.ProductID = "prod_other" }, wantHTTP: http.StatusNotFound, wantRead: true},
		{name: "different owner", change: func(_ *auth.User, e *domain.SubscriptionEvent) { e.UserID = "user_other" }, wantHTTP: http.StatusNotFound, wantRead: true},
		{name: "different customer", change: func(u *auth.User, _ *domain.SubscriptionEvent) { u.DodoCustomerID = new("cus_other") }, wantHTTP: http.StatusNotFound, wantRead: true},
		{name: "pending payment", paymentState: domain.CheckoutPending, wantState: domain.CheckoutPending, wantRead: true},
		{name: "expired subscription", change: func(_ *auth.User, e *domain.SubscriptionEvent) { e.Status = "expired" }, wantState: domain.CheckoutCanceled, wantRead: true},
		{name: "overdue subscription", change: func(_ *auth.User, e *domain.SubscriptionEvent) { e.Status = "past_due" }, wantState: domain.CheckoutFailed, wantRead: true},
		{name: "provider error", readError: errors.New("temporarily unavailable"), wantHTTP: http.StatusBadGateway, wantRead: true},
		{name: "provider checkout mismatch", readError: domain.ErrCheckoutMismatch, wantHTTP: http.StatusNotFound, wantRead: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			account := &auth.User{ID: "user_1", DodoCheckoutSessionID: new("cks_1"), SubscriptionTier: auth.TierFree}
			accounts := &testAccounts{user: account}
			event := domain.SubscriptionEvent{
				UserID: account.ID, SubscriptionID: "sub_1", ProductID: "prod_plus",
				CustomerID: "cus_1", Status: auth.StatusActive, OccurredAt: now.Add(-time.Minute),
			}
			if tt.change != nil {
				tt.change(account, &event)
			}
			read, wrote := false, false
			reader := checkoutReaderFunc(func(_ context.Context, sessionID string) (domain.CheckoutResult, error) {
				read = true
				if sessionID != "cks_1" {
					t.Fatalf("lookup used %q instead of the saved checkout", sessionID)
				}
				if tt.paymentState != "" || tt.readError != nil {
					return domain.CheckoutResult{State: tt.paymentState}, tt.readError
				}
				return domain.CheckoutResult{Subscription: &event}, nil
			})
			store := checkoutReconcilerFunc(func(_ context.Context, saved domain.SubscriptionEvent, product string, credits int, at time.Time) error {
				wrote = true
				if saved.CheckoutID != "cks_1" || saved.SubscriptionID != "sub_1" || product != "prod_plus" || credits != 10 || !at.Equal(now) {
					t.Fatalf("unexpected reconciliation: %+v", saved)
				}
				account.DodoSubscriptionID = new(saved.SubscriptionID)
				account.SubscriptionTier, account.SubscriptionStatus = auth.TierPlus, auth.StatusActive
				return nil
			})
			sync := NewCheckoutSync(accounts, reader, store, "prod_plus", 10)
			state, err := sync.Sync(t.Context(), account.ID, tt.checkoutID, tt.subscriptionID, now)
			if tt.wantHTTP != 0 {
				assertStatus(t, err, tt.wantHTTP)
			} else if err != nil || state != tt.wantState {
				t.Fatalf("got state %q, error %v, want %q", state, err, tt.wantState)
			}
			if read != tt.wantRead || wrote != tt.wantWrite {
				t.Fatalf("provider read=%t, store write=%t, want %t/%t", read, wrote, tt.wantRead, tt.wantWrite)
			}
		})
	}
}
