package gateway

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/drawbit/backend/internal/modules/auth"
	"github.com/drawbit/backend/internal/modules/billing/application"
	"github.com/drawbit/backend/internal/modules/billing/domain"
	"github.com/drawbit/backend/internal/modules/billing/infrastructure"
	"github.com/drawbit/backend/internal/modules/billing/interfaces"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type simulatedBillingProvider struct{}

func (simulatedBillingProvider) CreateCheckout(_ context.Context, input domain.Checkout) (domain.CheckoutSession, error) {
	return domain.CheckoutSession{ID: "session_" + input.UserID, URL: "https://checkout.dodopayments.com/test"}, nil
}

func (simulatedBillingProvider) CreatePortal(_ context.Context, customerID, _ string) (string, error) {
	return "https://customer.dodopayments.com/" + customerID, nil
}

func TestBillingRoutesWithPostgres(t *testing.T) {
	dbURL := os.Getenv("DRAWBIT_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("set DRAWBIT_TEST_DATABASE_URL to a migrated test database")
	}
	pool, err := pgxpool.New(t.Context(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	accounts := infrastructure.NewAccounts(pool)
	origin, err := url.Parse("http://localhost:3001")
	if err != nil {
		t.Fatal(err)
	}
	service := application.NewService(accounts, simulatedBillingProvider{}, origin, "prod_test_plus")
	router := NewRouter(RouterDeps{
		Config: cfg, Logger: logger, AuthModule: auth.NewModule(pool, cfg, logger),
		BillingHandler: interfaces.NewHandler(service, nil),
	})
	post := func(path, token, body string, expected int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1"+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != expected {
			t.Fatalf("%s returned %d, want %d: %s", path, rec.Code, expected, rec.Body)
		}
		return rec
	}
	post("/billing/checkout", "", "{}", http.StatusUnauthorized)
	post("/billing/portal", "", "", http.StatusUnauthorized)

	email := "billing-route-" + uuid.NewString() + "@example.test"
	defer func() {
		if _, err := pool.Exec(context.Background(), "DELETE FROM users WHERE email = $1", email); err != nil {
			t.Errorf("clean up test account: %v", err)
		}
	}()
	registration := post("/auth/register", "", `{"email":"`+email+`","password":"local-test-password"}`, http.StatusCreated)
	var registered struct {
		Data struct {
			Token string              `json:"accessToken"`
			User  struct{ ID string } `json:"user"`
		} `json:"data"`
	}
	if err := json.Unmarshal(registration.Body.Bytes(), &registered); err != nil || registered.Data.Token == "" {
		t.Fatalf("missing registration token: %v", err)
	}
	token, id := registered.Data.Token, registered.Data.User.ID
	post("/billing/checkout", token, `{"returnPath":"//external.test"}`, http.StatusBadRequest)
	post("/billing/checkout", token, `{"returnPath":"/canvas"}`, http.StatusCreated)
	user, err := accounts.FindByID(t.Context(), id)
	if err != nil || user.DodoCheckoutSessionID == nil || *user.DodoCheckoutSessionID != "session_"+id ||
		user.DodoProductID == nil || *user.DodoProductID != "prod_test_plus" {
		t.Fatalf("unexpected checkout references: %v", err)
	}
	saved, err := accounts.RecordCheckout(t.Context(), id, nil, "stale_session", "prod_test_plus")
	if err != nil || saved {
		t.Fatalf("stale checkout unexpectedly persisted: %t, %v", saved, err)
	}

	post("/billing/portal", token, "", http.StatusNotFound)
	if _, err := pool.Exec(t.Context(), `UPDATE users SET dodo_customer_id = 'cus_test',
		subscription_tier = 'Plus', subscription_status = 'active' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	portal := post("/billing/portal", token, "", http.StatusOK)
	if !strings.Contains(portal.Body.String(), "https://customer.dodopayments.com/cus_test") {
		t.Fatal("customer portal did not use the stored customer ID")
	}
	post("/billing/checkout", token, "{}", http.StatusConflict)
}
