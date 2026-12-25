package infrastructure

import (
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/shared/config"
)

func TestLeaseTTLForConfig(t *testing.T) {
	if got := leaseTTLForConfig(config.AIConfig{RequestDeadline: 24 * time.Second}); got != 60*time.Second {
		t.Fatalf("default 24s deadline: got %v, want 60s", got)
	}
	if got := leaseTTLForConfig(config.AIConfig{RequestDeadline: 48 * time.Second}); got != 60*time.Second {
		t.Fatalf("nib 48s deadline: got %v, want 60s", got)
	}
	if got := leaseTTLForConfig(config.AIConfig{RequestDeadline: 70 * time.Second}); got != 82*time.Second {
		t.Fatalf("custom 70s deadline: got %v, want 82s", got)
	}
	if got := leaseTTLForConfig(config.AIConfig{}); got < domain.PendingLeaseTTL {
		t.Fatalf("zero deadline lease %v shorter than PendingLeaseTTL %v", got, domain.PendingLeaseTTL)
	}
}
