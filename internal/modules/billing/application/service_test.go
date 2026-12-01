package application

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/billing/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
)

type testAccounts struct {
	user    *auth.User
	saved   bool
	product string
	session string
}

func (a *testAccounts) FindByID(context.Context, string) (*auth.User, error) {
	return a.user, nil
}

func (a *testAccounts) RecordCheckout(_ context.Context, _ string, previous *string, sessionID, productID string) (bool, error) {
	if previous != a.user.DodoCheckoutSessionID {
		return false, errors.New("checkout snapshot missing")
	}
	a.session, a.product = sessionID, productID
	return a.saved, nil
}

type testProvider struct {
	checkout domain.Checkout
	customer string
}

func (p *testProvider) CreateCheckout(_ context.Context, checkout domain.Checkout) (domain.CheckoutSession, error) {
	p.checkout = checkout
	return domain.CheckoutSession{ID: "checkout_1", URL: "https://checkout.dodopayments.com/test"}, nil
}

func (p *testProvider) CreatePortal(_ context.Context, customerID, _ string) (string, error) {
	p.customer = customerID
	return "https://customer.dodopayments.com/test", nil
}

func newTestBilling(t *testing.T) (*Service, *testAccounts, *testProvider) {
	t.Helper()
	origin, err := url.Parse("http://localhost:3001")
	if err != nil {
		t.Fatal(err)
	}
	accounts := &testAccounts{user: &auth.User{ID: "user_1", Email: new("account@example.test")}, saved: true}
	provider := &testProvider{}
	return NewService(accounts, provider, origin, "prod_plus"), accounts, provider
}

func TestCheckoutValidatesReturnPathAndPersistsProviderReference(t *testing.T) {
	service, accounts, provider := newTestBilling(t)
	for _, path := range []string{
		"https://external.test", "//external.test", "/\\external.test", "/%2fexternal.test",
		"/%5cexternal.test", "/%0a/test", "relative/path",
	} {
		t.Run(path, func(t *testing.T) {
			_, err := service.StartCheckout(t.Context(), "user_1", path)
			assertStatus(t, err, http.StatusBadRequest)
		})
	}
	if provider.checkout.UserID != "" {
		t.Fatal("invalid return path reached the provider")
	}

	link, err := service.StartCheckout(t.Context(), "user_1", "/canvas?id=2&status=active")
	if err != nil || link != "https://checkout.dodopayments.com/test" {
		t.Fatalf("unexpected checkout response: %q, %v", link, err)
	}
	if provider.checkout.UserID != "user_1" || provider.checkout.Email != "account@example.test" ||
		provider.checkout.ReturnURL != "http://localhost:3001/canvas?id=2" ||
		provider.checkout.CancelURL != "http://localhost:3001/canvas?id=2&status=cancelled" {
		t.Fatalf("unexpected checkout input: %+v", provider.checkout)
	}
	if accounts.session != "checkout_1" || accounts.product != "prod_plus" {
		t.Fatal("session and product references were not saved")
	}

	accounts.saved = false
	link, err = service.StartCheckout(t.Context(), "user_1", "/")
	assertStatus(t, err, http.StatusConflict)
	if link != "" {
		t.Fatal("a superseded checkout link was exposed")
	}
}

func TestCheckoutAndPortalRequireAnEligibleAccount(t *testing.T) {
	service, accounts, provider := newTestBilling(t)
	_, err := service.OpenPortal(t.Context(), "user_1")
	assertStatus(t, err, http.StatusNotFound)
	accounts.user.DodoCustomerID = new("customer_1")
	_, err = service.OpenPortal(t.Context(), "user_1")
	if err != nil || provider.customer != "customer_1" {
		t.Fatalf("portal did not use the saved customer: %q, %v", provider.customer, err)
	}

	accounts.user.SubscriptionTier = auth.TierPlus
	accounts.user.SubscriptionStatus = auth.StatusTrialing
	_, err = service.StartCheckout(t.Context(), "user_1", "/")
	assertStatus(t, err, http.StatusConflict)

	accounts.user.SubscriptionTier = auth.TierFree
	accounts.user.Email = nil
	_, err = service.StartCheckout(t.Context(), "user_1", "/")
	assertStatus(t, err, http.StatusBadRequest)

	accounts.user.IsAnonymous = true
	_, err = service.OpenPortal(t.Context(), "user_1")
	assertStatus(t, err, http.StatusForbidden)
	if provider.checkout.UserID != "" {
		t.Fatal("ineligible account reached the checkout provider")
	}
}

func assertStatus(t *testing.T, err error, status int) {
	t.Helper()
	var appErr *appErrors.AppError
	if !errors.As(err, &appErr) || appErr.HTTPStatus != status {
		t.Fatalf("wanted HTTP %d, got %v", status, err)
	}
}
