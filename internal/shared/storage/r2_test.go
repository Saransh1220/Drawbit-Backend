package storage

import (
	"context"
	"testing"

	"github.com/drawbit/backend/internal/shared/config"
)

func TestNewR2Client(t *testing.T) {
	ctx := context.Background()

	client, err := NewR2Client(ctx, config.StorageConfig{})
	if err != nil || client != nil {
		t.Fatalf("expected nil client without error when unconfigured, got client=%v err=%v", client, err)
	}

	_, err = NewR2Client(ctx, config.StorageConfig{
		Endpoint:        "https://account.r2.cloudflarestorage.com",
		AccessKeyID:     "key",
		SecretAccessKey: "secret",
	})
	if err == nil {
		t.Fatal("expected error when R2_BUCKET is empty")
	}

	client, err = NewR2Client(ctx, config.StorageConfig{
		Endpoint:        "https://account.r2.cloudflarestorage.com",
		Region:          "auto",
		Bucket:          "drawbit-storage",
		AccessKeyID:     "key",
		SecretAccessKey: "secret",
	})
	if err != nil || client == nil {
		t.Fatalf("expected initialized R2 client, got client=%v err=%v", client, err)
	}
}
