package config

import "testing"

func TestBootstrapAdminEmailValidation(t *testing.T) {
	t.Setenv("ENV", "development")
	t.Setenv("DRAWBIT_CLOUD_CANVAS_ENABLED", "false")
	t.Setenv("DRAWBIT_AI_ENABLED", "false")
	t.Setenv("DRAWBIT_STT_ENABLED", "false")
	t.Setenv("DODO_PAYMENTS_API_KEY", "")
	t.Setenv("DODO_PLUS_PRODUCT_ID", "")
	t.Setenv("DODO_PAYMENTS_WEBHOOK_KEY", "")

	t.Setenv("BOOTSTRAP_ADMIN_EMAIL", "  Admin@Example.COM ")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected valid bare email, got %v", err)
	}
	if cfg.Auth.BootstrapAdminEmail != "admin@example.com" {
		t.Fatalf("expected normalized email, got %q", cfg.Auth.BootstrapAdminEmail)
	}

	for _, bad := range []string{"not-an-email", "Admin <admin@example.com>"} {
		t.Setenv("BOOTSTRAP_ADMIN_EMAIL", bad)
		if _, err := Load(); err == nil {
			t.Fatalf("expected invalid BOOTSTRAP_ADMIN_EMAIL %q to fail", bad)
		}
	}
}
