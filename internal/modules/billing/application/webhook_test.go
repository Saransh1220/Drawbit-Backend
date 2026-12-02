package application

import (
	"errors"
	"fmt"
	"testing"
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
)

func TestDodoSubscriptionStatusMapping(t *testing.T) {
	for _, tc := range []struct {
		kind, provider string
		want           auth.SubscriptionStatus
	}{
		{"updated", "pending", auth.StatusInactive},
		{"active", "active", auth.StatusActive},
		{"active", "trialing", auth.StatusTrialing},
		{"renewed", "active", auth.StatusActive},
		{"unpaused", "active", auth.StatusActive},
		{"on_hold", "active", auth.StatusOnHold},
		{"paused", "paused", auth.StatusOnHold},
		{"past_due", "past_due", auth.StatusPastDue},
		{"failed", "failed", auth.StatusPastDue},
		{"cancelled", "cancelled", auth.StatusCanceled},
		{"expired", "expired", auth.StatusCanceled},
	} {
		t.Run(tc.kind+"_"+tc.provider, func(t *testing.T) {
			if got := subscriptionStatus("subscription."+tc.kind, tc.provider); got != tc.want {
				t.Fatalf("wanted %s; got %s", tc.want, got)
			}
		})
	}
}

func TestDecodeSubscriptionRejectsUnsafeEventAgeAndMetadata(t *testing.T) {
	now := time.Now().UTC()
	body := func(at time.Time, metadata string) []byte {
		return []byte(fmt.Sprintf(`{"type":"subscription.active","timestamp":%q,"data":{
			"subscription_id":"sub_1","product_id":"prod_1","status":"active","metadata":%s,
			"customer":{"customer_id":"cus_1","email":"example@example.test"}}}`, at.Format(time.RFC3339Nano), metadata))
	}
	for _, input := range [][]byte{
		body(now.Add(time.Hour), "{}"),
		body(now, `{"drawbit_user_id":"one","firebase_uid":"two"}`),
	} {
		if _, err := decodeSubscriptionEvent("evt_1", input, now); !errors.Is(err, ErrWebhookPayload) {
			t.Fatalf("expected invalid payload, got %v", err)
		}
	}
	event, err := decodeSubscriptionEvent("evt_1", body(now, `{"firebase_uid":"old_identity"}`), now)
	if err != nil || event.UserID != "old_identity" {
		t.Fatalf("legacy metadata was not read: %v", err)
	}
}
