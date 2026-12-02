package infrastructure

import (
	"context"
	"net/http"
	"strings"
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/billing/domain"
)

func (d *DodoClient) ReadCheckout(ctx context.Context, sessionID string) (domain.CheckoutResult, error) {
	if !domain.ValidProviderID(sessionID, 128) {
		return domain.CheckoutResult{}, domain.ErrCheckoutMismatch
	}
	var session struct {
		ID        string `json:"id"`
		PaymentID string `json:"payment_id"`
		Status    string `json:"payment_status"`
	}
	if err := d.request(ctx, http.MethodGet, "/checkouts/"+sessionID, nil, &session); err != nil {
		return domain.CheckoutResult{}, err
	}
	if session.ID != sessionID {
		return domain.CheckoutResult{}, domain.ErrCheckoutMismatch
	}
	if state := paymentState(session.Status); state != domain.CheckoutActive {
		return domain.CheckoutResult{State: state}, nil
	}
	if !domain.ValidProviderID(session.PaymentID, 128) {
		return domain.CheckoutResult{}, domain.ErrCheckoutMismatch
	}

	var payment struct {
		ID             string   `json:"payment_id"`
		CheckoutID     string   `json:"checkout_session_id"`
		SubscriptionID string   `json:"subscription_id"`
		Subscriptions  []string `json:"subscription_ids"`
		Status         string   `json:"status"`
		Customer       customer `json:"customer"`
	}
	if err := d.request(ctx, http.MethodGet, "/payments/"+session.PaymentID, nil, &payment); err != nil {
		return domain.CheckoutResult{}, err
	}
	if payment.ID != session.PaymentID || payment.CheckoutID != sessionID {
		return domain.CheckoutResult{}, domain.ErrCheckoutMismatch
	}
	if state := paymentState(payment.Status); state != domain.CheckoutActive {
		return domain.CheckoutResult{State: state}, nil
	}
	if payment.SubscriptionID == "" && len(payment.Subscriptions) == 1 {
		payment.SubscriptionID = payment.Subscriptions[0]
	}
	if payment.SubscriptionID == "" && len(payment.Subscriptions) == 0 {
		return domain.CheckoutResult{State: domain.CheckoutPending}, nil
	}
	if !domain.ValidProviderID(payment.SubscriptionID, 128) || len(payment.Subscriptions) > 1 ||
		(len(payment.Subscriptions) == 1 && payment.Subscriptions[0] != payment.SubscriptionID) {
		return domain.CheckoutResult{}, domain.ErrCheckoutMismatch
	}

	var subscription struct {
		ID          string            `json:"subscription_id"`
		ProductID   string            `json:"product_id"`
		Status      string            `json:"status"`
		Metadata    map[string]string `json:"metadata"`
		Customer    customer          `json:"customer"`
		CreatedAt   time.Time         `json:"created_at"`
		PeriodEnd   *time.Time        `json:"next_billing_date"`
		CancelAtEnd *bool             `json:"cancel_at_next_billing_date"`
	}
	if err := d.request(ctx, http.MethodGet, "/subscriptions/"+payment.SubscriptionID, nil, &subscription); err != nil {
		return domain.CheckoutResult{}, err
	}
	userID := subscription.Metadata["drawbit_user_id"]
	if subscription.ID != payment.SubscriptionID || subscription.Customer.ID != payment.Customer.ID ||
		!domain.ValidProviderID(subscription.Customer.ID, 128) ||
		!domain.ValidProviderID(subscription.ProductID, 128) ||
		!domain.ValidProviderID(userID, 64) ||
		(subscription.Metadata["firebase_uid"] != "" && subscription.Metadata["firebase_uid"] != userID) {
		return domain.CheckoutResult{}, domain.ErrCheckoutMismatch
	}
	return domain.CheckoutResult{Subscription: &domain.SubscriptionEvent{
		Type: "checkout.sync", OccurredAt: subscription.CreatedAt, SubscriptionID: subscription.ID,
		ProductID: subscription.ProductID, CustomerID: subscription.Customer.ID, UserID: userID,
		Email: strings.ToLower(strings.TrimSpace(subscription.Customer.Email)), Status: auth.SubscriptionStatus(subscription.Status),
		PeriodEnd: subscription.PeriodEnd, CancelAtEnd: subscription.CancelAtEnd,
	}}, nil
}

func paymentState(status string) domain.CheckoutState {
	switch status {
	case "succeeded":
		return domain.CheckoutActive
	case "canceled", "cancelled":
		return domain.CheckoutCanceled
	case "failed":
		return domain.CheckoutFailed
	default:
		return domain.CheckoutPending
	}
}
