package config

import (
	"encoding/base64"
	"testing"
)

func TestProductionRequiresGoogleClientID(t *testing.T) {
	t.Setenv("ENV", "production")
	t.Setenv("GOOGLE_CLIENT_ID", " ")
	if _, err := Load(); err == nil {
		t.Fatal("expected production config to reject a missing Google client ID")
	}

	t.Setenv("GOOGLE_CLIENT_ID", " test-client ")
	cfg, err := Load()
	if err != nil || cfg.Auth.GoogleClientID != "test-client" {
		t.Fatalf("expected production to accept a configured client ID, got %v", err)
	}
}
func TestBillingConfigValidation(t *testing.T) {
	for _, tt := range []struct {
		name, apiKey, product, mode, appURL string
		wantError                           bool
	}{
		{"disabled", "", "", BillingTestMode, "", false},
		{"test", "dodo_test_key", "prod_plus", BillingTestMode, "http://localhost:3001", false},
		{"live", "dodo_live_key", "prod_plus", BillingLiveMode, "https://drawbit.example", false},
		{"partial", "dodo_test_key", "", BillingTestMode, "http://localhost:3001", true},
		{"wrong key mode", "dodo_live_key", "prod_plus", BillingTestMode, "http://localhost:3001", true},
		{"invalid mode", "", "", "wrong", "", true},
		{"live HTTP", "dodo_live_key", "prod_plus", BillingLiveMode, "http://localhost:3001", true},
		{"origin with path", "dodo_test_key", "prod_plus", BillingTestMode, "https://drawbit.example/path", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := BillingConfig{APIKey: tt.apiKey, PlusProductID: tt.product, Environment: tt.mode}
			if err := cfg.validate(tt.appURL); (err != nil) != tt.wantError {
				t.Fatalf("validate returned %v, expected error: %v", err, tt.wantError)
			}
		})
	}
}
func TestDodoWebhookSecretValidation(t *testing.T) {
	t.Setenv("DODO_PAYMENTS_WEBHOOK_KEY", "your-dodo-webhook-secret")
	if key, err := loadDodoWebhookKey(); err != nil || len(key) != 0 {
		t.Fatal("sample secret must leave webhook disabled")
	}
	t.Setenv("DODO_PAYMENTS_WEBHOOK_KEY", "whsec_invalid")
	if _, err := loadDodoWebhookKey(); err == nil {
		t.Fatal("malformed webhook key was accepted")
	}
	t.Setenv("DODO_PAYMENTS_WEBHOOK_KEY", "whsec_"+base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	if key, err := loadDodoWebhookKey(); err != nil || len(key) != 32 {
		t.Fatal("a valid webhook key should decode")
	}
}
