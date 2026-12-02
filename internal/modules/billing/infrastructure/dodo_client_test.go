package infrastructure

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/drawbit/backend/internal/modules/billing/domain"
	"github.com/drawbit/backend/internal/shared/config"
)

func TestDodoCheckoutLookupFollowsProviderReferences(t *testing.T) {
	for _, tt := range []struct {
		name, paymentStatus, paymentCheckout string
		wantPaths                            int
		wantMismatch                         bool
	}{
		{"active", "succeeded", "cks_owned", 3, false},
		{"pending", "processing", "", 1, false},
		{"different checkout", "succeeded", "cks_other", 2, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer test-key" {
					t.Errorf("unexpected provider request: %s %s", r.Method, r.URL)
				}
				calls.Add(1)
				switch r.URL.Path {
				case "/checkouts/cks_owned":
					fmt.Fprintf(w, `{"id":"cks_owned","payment_id":"pay_owned","payment_status":%q}`, tt.paymentStatus)
				case "/payments/pay_owned":
					fmt.Fprintf(w, `{"payment_id":"pay_owned","checkout_session_id":%q,"status":"succeeded",
						"customer":{"customer_id":"cus_owned"},"subscription_ids":["sub_owned"]}`, tt.paymentCheckout)
				case "/subscriptions/sub_owned":
					fmt.Fprint(w, `{"subscription_id":"sub_owned","product_id":"prod_plus","status":"active",
						"created_at":"2026-11-01T15:00:00Z","customer":{"customer_id":"cus_owned"},
						"metadata":{"drawbit_user_id":"user_owned"}}`)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			client := NewDodoClient(config.BillingConfig{APIKey: "test-key"})
			client.baseURL = server.URL
			got, err := client.ReadCheckout(t.Context(), "cks_owned")
			if tt.wantMismatch {
				if !errors.Is(err, domain.ErrCheckoutMismatch) {
					t.Fatalf("expected checkout ownership mismatch, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			} else if tt.wantPaths == 1 && (got.State != domain.CheckoutPending || got.Subscription != nil) {
				t.Fatalf("expected pending checkout, got %+v", got)
			} else if tt.wantPaths == 3 && (got.Subscription == nil || !got.Subscription.GrantsPlus() ||
				got.Subscription.UserID != "user_owned" || got.Subscription.SubscriptionID != "sub_owned") {
				t.Fatalf("expected verified active subscription, got %+v", got.Subscription)
			}
			if int(calls.Load()) != tt.wantPaths {
				t.Fatalf("made %d provider requests, want %d", calls.Load(), tt.wantPaths)
			}
		})
	}
}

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
