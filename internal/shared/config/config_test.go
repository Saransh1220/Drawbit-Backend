package config

import "testing"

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
