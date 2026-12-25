package gateway

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/auth"
	"github.com/drawbit/backend/internal/modules/billing"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

var signingKey = []byte("local-webhook-test-key-of-sufficient-length")

func sendWebhook(router http.Handler, id string, sentAt time.Time, body []byte, sign bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/billing/webhook", bytes.NewReader(body))
	stamp := strconv.FormatInt(sentAt.Unix(), 10)
	req.Header.Set("Webhook-Id", id)
	req.Header.Set("Webhook-Timestamp", stamp)
	req.Header.Set("Webhook-Signature", "v1,invalid")
	if sign {
		mac := hmac.New(sha256.New, signingKey)
		io.WriteString(mac, id+"."+stamp+".")
		mac.Write(body)
		req.Header.Add("Webhook-Signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestDodoWebhookHTTPGuards(t *testing.T) {
	cfg := &config.Config{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	makeRouter := func() http.Handler {
		return NewRouter(RouterDeps{
			Config: cfg, Logger: logger, AuthModule: auth.NewModule(nil, cfg, logger),
			BillingHandler: billing.NewModule(nil, cfg),
		})
	}
	now := time.Now()
	ignored := []byte(`{"type":"payment.succeeded","data":{"billing":"example"}}`)
	if rec := sendWebhook(makeRouter(), "evt_disabled", now, ignored, true); rec.Code != 503 {
		t.Fatalf("disabled webhook expected 503, got %d", rec.Code)
	}
	cfg.Billing.WebhookKey = signingKey
	router := makeRouter()
	for _, test := range []struct {
		name   string
		stamp  time.Time
		body   []byte
		sign   bool
		status int
	}{
		{"bad_signature", now, ignored, false, 401},
		{"old_delivery", now.Add(-6 * time.Minute), ignored, true, 401},
		{"future_delivery", now.Add(6 * time.Minute), ignored, true, 401},
		{"signed_oversize", now, bytes.Repeat([]byte("x"), 256<<10+1), true, 413},
		{"signed_bad_json", now, []byte("{"), true, 400},
		{"rotated_signature_and_unsupported_event", now, ignored, true, 204},
	} {
		t.Run(test.name, func(t *testing.T) {
			rec := sendWebhook(router, "evt_"+test.name, test.stamp, test.body, test.sign)
			if rec.Code != test.status {
				t.Fatalf("wanted %d, got %d: %s", test.status, rec.Code, rec.Body)
			}
		})
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/billing/webhook", bytes.NewReader(ignored))
	req.Header.Set("Webhook-Id", "evt_tamper")
	stamp := strconv.FormatInt(now.Unix(), 10)
	req.Header.Set("Webhook-Timestamp", stamp)
	mac := hmac.New(sha256.New, signingKey)
	io.WriteString(mac, "evt_tamper."+stamp+".")
	mac.Write(append(append([]byte(nil), ignored...), byte(' ')))
	req.Header.Set("Webhook-Signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("changing signed body bytes should return 401, got %d", rec.Code)
	}
}

func TestDodoWebhookPostgresLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	dbURL := os.Getenv("DRAWBIT_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("set DRAWBIT_TEST_DATABASE_URL to a migrated test database")
	}
	pool, err := pgxpool.New(t.Context(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cfg := &config.Config{Billing: config.BillingConfig{
		WebhookKey: signingKey, PlusProductID: "prod_plus", MonthlyCredits: 10,
	}}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := NewRouter(RouterDeps{Config: cfg, Logger: logger,
		AuthModule: auth.NewModule(pool, cfg, logger), BillingHandler: billing.NewModule(pool, cfg),
	})

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	user, other := "usr_"+suffix, "other_"+suffix
	customer, sub := "cus_"+suffix, "sub_"+suffix
	email := user + "@example.test"
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		exec(`DELETE FROM dodo_webhook_events WHERE left(event_id, $1) = $2`, len(suffix)+1, suffix+"_")
		exec(`DELETE FROM users WHERE id IN ($1,$2)`, user, other)
	}()
	exec(`INSERT INTO users (id,email) VALUES ($1,$2),($3,$4)`, user, email, other, other+"@example.test")

	now := time.Now().UTC().Truncate(time.Microsecond)
	payload := func(kind, status, product, uid, subscription string, at time.Time, cancel bool) []byte {
		body, err := json.Marshal(map[string]any{"type": "subscription." + kind, "timestamp": at,
			"data": map[string]any{"subscription_id": subscription, "product_id": product, "status": status,
				"cancel_at_next_billing_date": cancel, "next_billing_date": now.Add(30 * 24 * time.Hour),
				"metadata": map[string]string{"drawbit_user_id": uid},
				"customer": map[string]string{"customer_id": customer, "email": email},
				"billing":  map[string]string{"street": "sensitive sample address"},
			}})
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	post := func(id string, body []byte, status int) {
		t.Helper()
		rec := sendWebhook(router, suffix+"_"+id, now, body, true)
		if rec.Code != status {
			t.Fatalf("%s wanted %d, got %d: %s", id, status, rec.Code, rec.Body)
		}
	}
	account := func(tier, status string, credits int, cancel bool) {
		t.Helper()
		var gotTier, gotStatus string
		var gotCredits int
		var gotCancel bool
		err := pool.QueryRow(t.Context(), `SELECT subscription_tier, subscription_status,
			ai_credits_remaining, cancel_at_period_end FROM users WHERE id=$1`, user).
			Scan(&gotTier, &gotStatus, &gotCredits, &gotCancel)
		if err != nil || gotTier != tier || gotStatus != status || gotCredits != credits || gotCancel != cancel {
			t.Fatalf("wanted %s/%s credits=%d cancel=%t; got %s/%s credits=%d cancel=%t (%v)",
				tier, status, credits, cancel, gotTier, gotStatus, gotCredits, gotCancel, err)
		}
	}

	active := payload("active", "active", "prod_plus", user, sub, now.Add(-time.Minute), false)
	post("active", active, 503)
	account("Free", "inactive", 0, false)
	var storedOutcome, storedReason string
	if err := pool.QueryRow(t.Context(), `SELECT outcome,reason FROM dodo_webhook_events WHERE event_id=$1`, suffix+"_active").
		Scan(&storedOutcome, &storedReason); err != nil || storedOutcome != "unresolved" || storedReason != "checkout_not_linked" {
		t.Fatalf("expected an auditable unmatched event: %s %s %v", storedOutcome, storedReason, err)
	}
	exec(`UPDATE users SET dodo_checkout_session_id='checkout_test', dodo_product_id='prod_plus' WHERE id=$1`, user)
	post("email_only", payload("active", "active", "prod_plus", "", sub, now.Add(-time.Minute), false), 503)
	account("Free", "inactive", 0, false)
	post("unrelated", payload("active", "active", "other_product", user, sub, now.Add(-time.Minute), false), 204)
	account("Free", "inactive", 0, false)
	const parallel = 8
	var wg sync.WaitGroup
	results := make(chan int, parallel)
	for range parallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- sendWebhook(router, suffix+"_active", now, active, true).Code
		}()
	}
	wg.Wait()
	close(results)
	for code := range results {
		if code != 204 {
			t.Fatalf("concurrent replay returned %d", code)
		}
	}

	account("Plus", "active", 10, false)
	exec(`UPDATE users SET ai_credits_remaining=3 WHERE id=$1`, user)
	post("active", active, 204)
	account("Plus", "active", 3, false)
	post("active", payload("renewed", "active", "prod_plus", user, sub, now, false), 409)
	account("Plus", "active", 3, false)
	var retainedPII bool
	if err := pool.QueryRow(t.Context(), `SELECT payload::text LIKE '%sensitive sample address%' FROM dodo_webhook_events WHERE event_id=$1`,
		suffix+"_active").Scan(&retainedPII); err != nil || retainedPII {
		t.Fatalf("audit leaked raw billing data: %v", err)
	}

	pausedAt := now.Add(-20 * time.Second)
	post("paused", payload("paused", "paused", "prod_plus", user, sub, pausedAt, false), 204)
	account("Free", "on_hold", 0, false)
	post("tie", payload("active", "active", "prod_plus", user, sub, pausedAt, false), 204)
	post("stale", payload("active", "active", "prod_plus", user, sub, pausedAt.Add(-time.Second), false), 204)
	account("Free", "on_hold", 0, false)
	post("wrong_owner", payload("active", "active", "prod_plus", other, sub, now.Add(-10*time.Second), false), 204)
	account("Free", "on_hold", 0, false)
	post("resumed", payload("unpaused", "active", "prod_plus", user, sub, now.Add(-9*time.Second), true), 204)
	account("Plus", "active", 3, true)
	cancel := payload("cancelled", "cancelled", "prod_plus", user, sub, now.Add(-8*time.Second), true)
	// Simulate a database failure after the audit insert. A replay must be able
	// to apply the event once the transient failure clears.
	constraint := "webhook_test_failure_" + suffix
	exec(`ALTER TABLE users ADD CONSTRAINT ` + constraint + ` CHECK (id <> '` + user + `' OR subscription_status <> 'canceled')`)
	defer exec(`ALTER TABLE users DROP CONSTRAINT IF EXISTS ` + constraint)
	post("cancel", cancel, 503)
	account("Plus", "active", 3, true)
	var failedAuditRows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM dodo_webhook_events WHERE event_id=$1`, suffix+"_cancel").
		Scan(&failedAuditRows); err != nil || failedAuditRows != 0 {
		t.Fatalf("failed update must roll back the audit row: %v", err)
	}
	exec(`ALTER TABLE users DROP CONSTRAINT ` + constraint)
	post("cancel", cancel, 204)
	account("Free", "canceled", 0, false)

	newSub := "new_" + sub
	post("replacement", payload("active", "active", "prod_plus", user, newSub, now.Add(-7*time.Second), false), 204)
	account("Plus", "active", 3, false)
	post("obsolete", payload("expired", "expired", "prod_plus", user, sub, now.Add(-6*time.Second), false), 204)
	account("Plus", "active", 3, false)
	post("plan_changed", payload("plan_changed", "active", "other_product", user, newSub, now.Add(-5*time.Second), false), 204)
	account("Free", "canceled", 0, false)
	// Legacy fallback row (no billing period anchor) resets when month changes.
	exec(`UPDATE users SET ai_credits_reset_month='2000-01', ai_credits_next_reset_at=NULL, ai_credits_period_end=NULL, ai_credits_cycle_anchor=NULL WHERE id=$1`, user)
	post("new_month", payload("renewed", "active", "prod_plus", user, newSub, now.Add(-4*time.Second), false), 204)
	account("Plus", "active", 10, false)

	// Same-period renewed replay (jittered +12h) must NOT reset spent credits.
	exec(`UPDATE users SET ai_credits_remaining=4 WHERE id=$1`, user)
	samePeriodPayload := func(periodEnd time.Time, at time.Time) []byte {
		body, err := json.Marshal(map[string]any{"type": "subscription.renewed", "timestamp": at,
			"data": map[string]any{"subscription_id": newSub, "product_id": "prod_plus", "status": "active",
				"cancel_at_next_billing_date": false, "next_billing_date": periodEnd,
				"metadata": map[string]string{"drawbit_user_id": user},
				"customer": map[string]string{"customer_id": customer, "email": email},
			}})
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	post("same_period_renew", samePeriodPayload(now.Add(30*24*time.Hour+12*time.Hour), now.Add(-3*time.Second)), 204)
	account("Plus", "active", 4, false)

	// Advancing next_billing_date to a later cycle (+60d from now, simulating a multi-month period)
	// resets credits to 10, stores the full period_end, and steps next_reset_at by 1 month.
	nextPeriodEnd := now.Add(60 * 24 * time.Hour)
	post("real_renewal", samePeriodPayload(nextPeriodEnd, now.Add(-2*time.Second)), 204)
	account("Plus", "active", 10, false)
	var storedReset, storedPeriodEnd time.Time
	if err := pool.QueryRow(t.Context(), `SELECT ai_credits_next_reset_at, ai_credits_period_end FROM users WHERE id=$1`, user).Scan(&storedReset, &storedPeriodEnd); err != nil {
		t.Fatal(err)
	}
	if !storedPeriodEnd.Equal(nextPeriodEnd) {
		t.Fatalf("expected ai_credits_period_end=%v, got %v", nextPeriodEnd, storedPeriodEnd)
	}
	if !storedReset.After(now.Add(27*24*time.Hour)) || !storedReset.Before(now.Add(33*24*time.Hour)) {
		t.Fatalf("expected monthly stepped ai_credits_next_reset_at (~1 month after %v), got %v", now, storedReset)
	}

	// Cancel at period end preserves remaining balance, then un-canceling in the same period
	// preserves credits without double-granting.
	exec(`UPDATE users SET ai_credits_remaining=3 WHERE id=$1`, user)
	cancelPendingBody := func(cancel bool, periodEnd, at time.Time) []byte {
		body, err := json.Marshal(map[string]any{"type": "subscription.updated", "timestamp": at,
			"data": map[string]any{"subscription_id": newSub, "product_id": "prod_plus", "status": "active",
				"cancel_at_next_billing_date": cancel, "next_billing_date": periodEnd,
				"metadata": map[string]string{"drawbit_user_id": user},
				"customer": map[string]string{"customer_id": customer, "email": email},
			}})
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	post("schedule_cancel", cancelPendingBody(true, nextPeriodEnd, now.Add(-time.Second)), 204)
	account("Plus", "active", 3, true)
	post("uncancel_same_period", cancelPendingBody(false, nextPeriodEnd, now.Add(-500*time.Millisecond)), 204)
	account("Plus", "active", 3, false)

	// Final cancellation followed by a stale renewal must stay canceled with 0 credits.
	finalCancelAt := now.Add(-100 * time.Millisecond)
	post("final_cancel", payload("cancelled", "cancelled", "prod_plus", user, newSub, finalCancelAt, true), 204)
	account("Free", "canceled", 0, false)
	post("stale_renew_after_cancel", samePeriodPayload(now.Add(90*24*time.Hour), finalCancelAt.Add(-time.Second)), 204)
	account("Free", "canceled", 0, false)
	post("tie_renew_after_cancel", samePeriodPayload(now.Add(90*24*time.Hour), finalCancelAt), 204)
	account("Free", "canceled", 0, false)

	// Starting a brand-new subscription AFTER the prior canceled cycle already expired grants fresh credits.
	exec(`UPDATE users SET ai_credits_next_reset_at=$2, ai_credits_period_end=$2, ai_credits_cycle_anchor=$2 WHERE id=$1`,
		user, now.Add(-24*time.Hour))
	returnedSub := "ret_" + sub
	returnedEnd := now.Add(30 * 24 * time.Hour)
	returnedBody, err := json.Marshal(map[string]any{"type": "subscription.active", "timestamp": now,
		"data": map[string]any{"subscription_id": returnedSub, "product_id": "prod_plus", "status": "active",
			"cancel_at_next_billing_date": false, "next_billing_date": returnedEnd,
			"metadata": map[string]string{"drawbit_user_id": user},
			"customer": map[string]string{"customer_id": customer, "email": email},
		}})
	if err != nil {
		t.Fatal(err)
	}
	post("resubscribe_after_expiry", returnedBody, 204)
	account("Plus", "active", 10, false)
}
