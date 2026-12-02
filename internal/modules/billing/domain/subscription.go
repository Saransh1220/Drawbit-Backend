package domain

import "errors"

var ErrCheckoutMismatch = errors.New("checkout identifiers do not match")

type CheckoutState string

const (
	CheckoutActive   CheckoutState = "active"
	CheckoutPending  CheckoutState = "pending"
	CheckoutCanceled CheckoutState = "canceled"
	CheckoutFailed   CheckoutState = "failed"
)

type CheckoutResult struct {
	State        CheckoutState
	Subscription *SubscriptionEvent
}

// Checkout describes the Drawbit-selected purchase passed to a payment provider.
type Checkout struct {
	UserID, ProductID, Email, Name, CustomerID string
	ReturnURL, CancelURL                       string
}

type CheckoutSession struct {
	ID  string
	URL string
}

func ValidProviderID(value string, limit int) bool {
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
