package application

import (
	"context"
	"errors"
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/billing/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
)

type CheckoutReader interface {
	ReadCheckout(ctx context.Context, sessionID string) (domain.CheckoutResult, error)
}

type CheckoutReconciler interface {
	ReconcileCheckout(ctx context.Context, event domain.SubscriptionEvent, productID string, monthlyCredits int, now time.Time) error
}

type CheckoutSync struct {
	accounts Accounts
	reader   CheckoutReader
	store    CheckoutReconciler
	product  string
	credits  int
}

func NewCheckoutSync(accounts Accounts, reader CheckoutReader, store CheckoutReconciler, product string, credits int) *CheckoutSync {
	return &CheckoutSync{accounts: accounts, reader: reader, store: store, product: product, credits: credits}
}

func (s *CheckoutSync) Sync(ctx context.Context, userID, checkoutID, subscriptionID string, now time.Time) (domain.CheckoutState, error) {
	const unavailable = "Could not verify checkout right now. Please try again."
	if (checkoutID != "" && !domain.ValidProviderID(checkoutID, 128)) ||
		(subscriptionID != "" && !domain.ValidProviderID(subscriptionID, 128)) {
		return "", appErrors.NewBadRequest("Invalid checkout reference.")
	}
	user, err := billingAccount(ctx, s.accounts, userID)
	if err != nil {
		return "", err
	}
	ownedCheckout := textValue(user.DodoCheckoutSessionID)
	if ownedCheckout == "" || (checkoutID != "" && checkoutID != ownedCheckout) {
		return "", appErrors.NewNotFound("Checkout for this account")
	}
	if user.HasActivePlus() {
		if subscriptionID != "" && subscriptionID != textValue(user.DodoSubscriptionID) {
			return "", appErrors.NewNotFound("Checkout for this account")
		}
		return domain.CheckoutActive, nil
	}
	if s.reader == nil {
		return "", billingUnavailable()
	}

	// The provider lookup starts from the checkout saved by Drawbit. Redirect
	// parameters can confirm an identifier but never choose a payment to inspect.
	result, err := s.reader.ReadCheckout(ctx, ownedCheckout)
	if errors.Is(err, domain.ErrCheckoutMismatch) {
		return "", appErrors.NewNotFound("Checkout for this account")
	}
	if err != nil {
		return "", providerError(unavailable, err)
	}
	if result.Subscription == nil {
		return result.State, nil
	}
	event := *result.Subscription
	if event.UserID != user.ID || event.ProductID != s.product ||
		(textValue(user.DodoCustomerID) != "" && textValue(user.DodoCustomerID) != event.CustomerID) ||
		(subscriptionID != "" && subscriptionID != event.SubscriptionID) {
		return "", appErrors.NewNotFound("Checkout for this account")
	}
	event.Status = subscriptionStatus("", string(event.Status))
	if !event.GrantsPlus() {
		switch event.Status {
		case auth.StatusCanceled:
			return domain.CheckoutCanceled, nil
		case auth.StatusPastDue:
			return domain.CheckoutFailed, nil
		}
		return domain.CheckoutPending, nil
	}
	if event.OccurredAt.IsZero() || event.OccurredAt.After(now.Add(5*time.Minute)) {
		return "", providerError(unavailable, errors.New("invalid subscription creation time"))
	}
	event.CheckoutID = ownedCheckout
	event.OccurredAt = event.OccurredAt.UTC().Truncate(time.Microsecond)
	if err := s.store.ReconcileCheckout(ctx, event, s.product, s.credits, now); err != nil {
		return "", appErrors.NewInternal("Could not update the billing account.", err)
	}
	updated, err := billingAccount(ctx, s.accounts, userID)
	if err != nil {
		return "", err
	}
	if updated.HasActivePlus() && textValue(updated.DodoSubscriptionID) == event.SubscriptionID {
		return domain.CheckoutActive, nil
	}
	return domain.CheckoutPending, nil
}
