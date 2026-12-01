package infrastructure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/drawbit/backend/internal/modules/billing/domain"
	"github.com/drawbit/backend/internal/shared/config"
)

func TestDodoCheckoutAndPortalContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("unexpected Dodo request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/checkouts":
			var payload struct {
				Products  []product         `json:"product_cart"`
				Customer  customer          `json:"customer"`
				Metadata  map[string]string `json:"metadata"`
				ReturnURL string            `json:"return_url"`
				CancelURL string            `json:"cancel_url"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode checkout: %v", err)
			}
			if len(payload.Products) != 1 || payload.Products[0] != (product{ID: "prod_plus", Quantity: 1}) ||
				payload.Customer.ID != "cus_123" || payload.Customer.Email != "" ||
				payload.Metadata["drawbit_user_id"] != "user_1" || payload.Metadata["plan"] != "plus" ||
				payload.ReturnURL != "http://localhost:3001/" || payload.CancelURL != "http://localhost:3001/?status=cancelled" {
				t.Errorf("unexpected checkout payload: %+v", payload)
			}
			fmt.Fprint(w, `{"session_id":"session_1","checkout_url":"https://checkout.dodopayments.com/test"}`)
		case "/customers/cus_123/customer-portal/session":
			if r.URL.Query().Get("send_email") != "false" || r.URL.Query().Get("return_url") != "http://localhost:3001/" {
				t.Errorf("unexpected portal query: %v", r.URL.Query())
			}
			fmt.Fprint(w, `{"link":"https://customer.dodopayments.com/test"}`)
		default:
			t.Errorf("unexpected Dodo path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := NewDodoClient(config.BillingConfig{APIKey: "test-key", Environment: config.BillingTestMode})
	client.baseURL = server.URL
	checkout, err := client.CreateCheckout(t.Context(), domain.Checkout{
		UserID: "user_1", ProductID: "prod_plus", CustomerID: "cus_123",
		ReturnURL: "http://localhost:3001/", CancelURL: "http://localhost:3001/?status=cancelled",
	})
	if err != nil || checkout.ID != "session_1" {
		t.Fatalf("unexpected checkout result: %+v, %v", checkout, err)
	}
	portal, err := client.CreatePortal(t.Context(), "cus_123", "http://localhost:3001/")
	if err != nil || portal != "https://customer.dodopayments.com/test" {
		t.Fatalf("unexpected portal result: %q, %v", portal, err)
	}
}

func TestDodoRejectsInvalidHostedRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"session_id":"session_1","checkout_url":"javascript:alert(1)"}`)
	}))
	defer server.Close()
	client := NewDodoClient(config.BillingConfig{APIKey: "test-key"})
	client.baseURL = server.URL
	_, err := client.CreateCheckout(t.Context(), domain.Checkout{})
	if err == nil {
		t.Fatal("expected an invalid provider URL to be rejected")
	}
}
