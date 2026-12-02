package application

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/billing/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
)

type Accounts interface {
	FindByID(context.Context, string) (*auth.User, error)
	RecordCheckout(ctx context.Context, userID string, previousSessionID *string, sessionID, productID string) (bool, error)
}

type Provider interface {
	CreateCheckout(context.Context, domain.Checkout) (domain.CheckoutSession, error)
	CreatePortal(ctx context.Context, customerID, returnURL string) (string, error)
}

type Service struct {
	accounts  Accounts
	provider  Provider
	appURL    *url.URL
	productID string
}

func NewService(accounts Accounts, provider Provider, appURL *url.URL, productID string) *Service {
	return &Service{accounts: accounts, provider: provider, appURL: appURL, productID: productID}
}

func (s *Service) StartCheckout(ctx context.Context, userID, returnPath string) (string, error) {
	user, err := s.account(ctx, userID)
	if err != nil {
		return "", err
	}
	if user.HasActivePlus() {
		return "", appErrors.NewConflict("Plus is already active on this account.")
	}
	email := textValue(user.Email)
	if email == "" {
		return "", appErrors.NewBadRequest("An email address is required to start checkout.")
	}

	returnURL, err := s.checkoutReturnURL(returnPath)
	if err != nil {
		return "", err
	}
	cancelURL := *returnURL
	query := cancelURL.Query()
	query.Set("status", "cancelled")
	cancelURL.RawQuery = query.Encode()

	name := textValue(user.DisplayName)
	if name == "" {
		name = email
	}
	session, err := s.provider.CreateCheckout(ctx, domain.Checkout{
		UserID: user.ID, ProductID: s.productID,
		Email: email, Name: name, CustomerID: textValue(user.DodoCustomerID),
		ReturnURL: returnURL.String(), CancelURL: cancelURL.String(),
	})
	if err != nil {
		return "", providerError("Checkout is temporarily unavailable. Please try again.", err)
	}

	saved, err := s.accounts.RecordCheckout(ctx, user.ID, user.DodoCheckoutSessionID, session.ID, s.productID)
	if err != nil {
		return "", appErrors.NewInternal("The checkout could not be saved. Please try again.", err)
	}
	if !saved {
		return "", appErrors.NewConflict("Checkout or billing changed while this request was running. Refresh and try again.")
	}
	return session.URL, nil
}

func (s *Service) OpenPortal(ctx context.Context, userID string) (string, error) {
	user, err := s.account(ctx, userID)
	if err != nil {
		return "", err
	}
	customerID := textValue(user.DodoCustomerID)
	if customerID == "" {
		return "", appErrors.NewNotFound("Billing customer for this account")
	}
	link, err := s.provider.CreatePortal(ctx, customerID, s.appURL.String())
	if err != nil {
		return "", providerError("The billing portal is temporarily unavailable. Please try again.", err)
	}
	return link, nil
}

func (s *Service) account(ctx context.Context, userID string) (*auth.User, error) {
	user, err := billingAccount(ctx, s.accounts, userID)
	if err != nil {
		return nil, err
	}
	if s.provider == nil {
		return nil, billingUnavailable()
	}
	return user, nil
}

func billingAccount(ctx context.Context, accounts Accounts, userID string) (*auth.User, error) {
	user, err := accounts.FindByID(ctx, userID)
	if err != nil {
		return nil, appErrors.NewInternal("Could not load the billing account.", err)
	}
	if user == nil {
		return nil, appErrors.NewUnauthorized("Sign in to manage billing.")
	}
	if user.IsAnonymous {
		return nil, appErrors.NewForbidden("Sign in with an account to manage billing.")
	}
	return user, nil
}

func billingUnavailable() *appErrors.AppError {
	return &appErrors.AppError{
		Code: "BILLING_UNAVAILABLE", HTTPStatus: http.StatusServiceUnavailable,
		Message: "Billing is currently unavailable.",
	}
}

func (s *Service) checkoutReturnURL(path string) (*url.URL, error) {
	if path == "" {
		path = "/"
	}
	ref, err := url.Parse(path)
	if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") ||
		ref.Host != "" || ref.Scheme != "" || strings.HasPrefix(ref.Path, "//") ||
		strings.ContainsRune(ref.Path, '\\') || strings.ContainsFunc(ref.Path, unicode.IsControl) {
		return nil, appErrors.NewBadRequest("Checkout returnPath must be a relative path on Drawbit.")
	}

	target := s.appURL.ResolveReference(ref)
	query := target.Query()
	for _, key := range []string{"status", "payment_id", "subscription_id", "checkout_session_id", "email"} {
		query.Del(key)
	}
	target.RawQuery = query.Encode()
	return target, nil
}

func textValue(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func providerError(message string, cause error) *appErrors.AppError {
	return &appErrors.AppError{
		Code: "BILLING_PROVIDER_ERROR", HTTPStatus: http.StatusBadGateway,
		Message: message, Err: cause,
	}
}
