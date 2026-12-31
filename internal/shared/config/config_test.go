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

func TestAIConfigValidation(t *testing.T) {
	baseValid := AIConfig{
		Enabled:                 true,
		OpenRouterAPIKey:        "sk-or-test-key",
		OpenRouterModel:         "openrouter/free",
		OpenRouterJSONMode:      AIJSONModeSchema,
		PerAccountPerMinute:     6,
		PerAccountPerHour:       60,
		GlobalPerMinute:         30,
		GlobalConcurrency:       4,
		MaxOutputTokensDiagram:  1600,
		MaxOutputTokensSketch:   2048,
		MaxOutputTokensNodeDocs: 2048,
		RequestDeadline:         24_000_000_000,
		ProviderTimeout:         19_000_000_000,
	}
	if err := (AIConfig{Enabled: false}).validate(); err != nil {
		t.Fatalf("disabled AI config must validate: %v", err)
	}
	if err := baseValid.validate(); err != nil {
		t.Fatalf("valid AI config failed: %v", err)
	}
	missingKey := baseValid
	missingKey.OpenRouterAPIKey = ""
	if err := missingKey.validate(); err == nil || err.Error() != "OPENROUTER_API_KEY is required when DRAWBIT_AI_ENABLED is true" {
		t.Fatalf("unexpected missing-key error: %v", err)
	}
	missingModel := baseValid
	missingModel.OpenRouterModel = ""
	if err := missingModel.validate(); err == nil {
		t.Fatal("expected error for missing OPENROUTER_MODEL")
	}
	badMode := baseValid
	badMode.OpenRouterJSONMode = "xml"
	if err := badMode.validate(); err == nil {
		t.Fatal("expected error for invalid OPENROUTER_JSON_MODE")
	}
	badTimeout := baseValid
	badTimeout.ProviderTimeout = badTimeout.RequestDeadline
	if err := badTimeout.validate(); err == nil {
		t.Fatal("expected error when provider timeout >= request deadline")
	}
}

func TestAIWorkflowOverrides(t *testing.T) {
	t.Setenv("AI_PLAYGROUND_PROVIDER", "Groq")
	t.Setenv("AI_PLAYGROUND_MODEL", "candidate-model")
	t.Setenv("AI_PLAYGROUND_MAX_TOKENS", "2500")
	t.Setenv("AI_PLAYGROUND_TIMEOUT", "35s")
	defaults := AIConfig{OpenRouterModel: "default-model"}
	settings := defaults.ResolveWorkflow(loadAIWorkflow("AI_PLAYGROUND"))
	if settings.Provider != AIProviderGroq || settings.Model != "candidate-model" ||
		settings.MaxTokens != 2500 || settings.Timeout.Seconds() != 35 {
		t.Fatalf("unexpected Playground config: %+v", settings)
	}
	if err := defaults.validateWorkflow("AI_PLAYGROUND", settings); err == nil {
		t.Fatal("Groq workflow must have its own provider credentials")
	}
	defaults.GroqAPIKey = "test"
	if err := defaults.validateWorkflow("AI_PLAYGROUND", settings); err != nil {
		t.Fatal(err)
	}
	if inherited := defaults.ResolveWorkflow(AIWorkflowConfig{}); inherited.Provider != AIProviderOpenRouter || inherited.Model != "default-model" {
		t.Fatalf("unexpected inherited route: %+v", inherited)
	}
}
