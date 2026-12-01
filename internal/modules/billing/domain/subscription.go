package domain

// Checkout describes the Drawbit-selected purchase passed to a payment provider.
type Checkout struct {
	UserID, ProductID, Email, Name, CustomerID string
	ReturnURL, CancelURL                       string
}

type CheckoutSession struct {
	ID  string
	URL string
}
