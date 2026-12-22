package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/ai"
	"github.com/drawbit/backend/internal/modules/ai/application"
	"github.com/drawbit/backend/internal/modules/ai/domain"
	aiInfra "github.com/drawbit/backend/internal/modules/ai/infrastructure"
	aiHTTP "github.com/drawbit/backend/internal/modules/ai/interfaces"
	"github.com/drawbit/backend/internal/modules/auth"
	authDomain "github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/billing"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/drawbit/backend/internal/shared/crypto"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

type fakeAIGenerator struct {
	fn    func(context.Context, domain.ProviderRequest) (domain.ProviderResponse, error)
	calls atomic.Int32
}

func (f *fakeAIGenerator) Generate(ctx context.Context, req domain.ProviderRequest) (domain.ProviderResponse, error) {
	f.calls.Add(1)
	if f.fn != nil {
		return f.fn(ctx, req)
	}
	return domain.ProviderResponse{Content: `{"mermaid":"flowchart LR\nA[Client]-->B[API]","markdown":"## Flow\nOK.","answer":"Generated diagram."}`}, nil
}

func (f *fakeAIGenerator) Stream(_ context.Context, req domain.ProviderRequest, emit func(string) error) (domain.ProviderResponse, error) {
	f.calls.Add(1)
	content := "This is the selected boundary."
	if !req.PlainText {
		content = `{"edits":[{"nodeId":"selected","label":"Updated"}]}`
	}
	if err := emit(content); err != nil {
		return domain.ProviderResponse{}, err
	}
	return domain.ProviderResponse{Content: content, FinishReason: "stop"}, nil
}

type noopLimiter struct{}

func (noopLimiter) Acquire(context.Context, string) (func(), time.Duration, error) {
	return func() {}, 0, nil
}

func TestAIGenerateWithPostgresAndRedis(t *testing.T) {
	if testing.Short() || os.Getenv("DRAWBIT_TEST_DATABASE_URL") == "" {
		t.Skip("requires DRAWBIT_TEST_DATABASE_URL pointing to a migrated PostgreSQL database")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, os.Getenv("DRAWBIT_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.AI = config.AIConfig{
		Enabled:                 true,
		OpenRouterAPIKey:        "sk-test",
		OpenRouterModel:         "openrouter/free",
		OpenRouterJSONMode:      config.AIJSONModeSchema,
		PerAccountPerMinute:     10,
		PerAccountPerHour:       60,
		GlobalPerMinute:         50,
		GlobalConcurrency:       4,
		MaxOutputTokensDiagram:  1600,
		MaxOutputTokensSketch:   2048,
		MaxOutputTokensNodeDocs: 2048,
		RequestDeadline:         10 * time.Second,
		ProviderTimeout:         5 * time.Second,
	}
	keyring, err := crypto.NewKeyring("ai-test-v1", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)), "")
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	authMod := auth.NewModule(pool, cfg, logger)

	var limiter application.Limiter = noopLimiter{}
	if redisURL := os.Getenv("DRAWBIT_TEST_REDIS_URL"); redisURL != "" {
		opt, err := redis.ParseURL(redisURL)
		if err != nil {
			t.Fatal(err)
		}
		rc := redis.NewClient(opt)
		t.Cleanup(func() { _ = rc.Close() })
		limiter = aiInfra.NewRedisLimiter(rc, cfg.AI)
	}

	var nowMu sync.Mutex
	currentTime := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return currentTime
	}
	setClock := func(ts time.Time) {
		nowMu.Lock()
		currentTime = ts
		nowMu.Unlock()
	}

	gen := &fakeAIGenerator{}
	store := aiInfra.NewPostgresStore(pool, keyring)
	svc := application.NewService(cfg.AI, 10, gen, store, limiter, application.WithClock(clock), application.WithLogger(logger))
	aiMod := &ai.Module{Handler: aiHTTP.NewHandler(svc), Service: svc, Store: store}

	router := NewRouter(RouterDeps{
		Config:         cfg,
		Logger:         logger,
		DBPool:         pool,
		AuthModule:     authMod,
		BillingHandler: billing.NewModule(pool, cfg),
		AIModule:       aiMod,
	})

	createUser := func(tier authDomain.SubscriptionTier, status authDomain.SubscriptionStatus, anon bool, credits int, month string) (string, string) {
		t.Helper()
		id := "ai_test_" + uuid.NewString()
		var email *string
		if !anon {
			e := id + "@example.test"
			email = &e
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO users (id, email, is_anonymous, subscription_tier, subscription_status, ai_credits_remaining, ai_credits_limit, ai_credits_reset_month)
			VALUES ($1, $2, $3, $4, $5, $6, 10, NULLIF($7, ''))
		`, id, email, anon, tier, status, credits, month); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), "DELETE FROM users WHERE id = $1", id) })
		tok, _, err := authMod.TokenService.GenerateAccessToken(&authDomain.User{ID: id, IsAnonymous: anon, SubscriptionTier: tier, SubscriptionStatus: status})
		if err != nil {
			t.Fatal(err)
		}
		return id, tok
	}

	postAI := func(token string, body any) *httptest.ResponseRecorder {
		data, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/generate", bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Entitlement denials happen before provider call
	if rec := postAI("", map[string]any{}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no session: got %d", rec.Code)
	}
	_, guestTok := createUser(authDomain.TierPlus, authDomain.StatusActive, true, 10, "2026-12")
	_, freeTok := createUser(authDomain.TierFree, authDomain.StatusInactive, false, 0, "2026-12")
	_, pastDueTok := createUser(authDomain.TierPlus, authDomain.StatusPastDue, false, 10, "2026-12")
	for name, tok := range map[string]string{"guest": guestTok, "free": freeTok, "past_due": pastDueTok} {
		rec := postAI(tok, map[string]any{"requestId": uuid.NewString(), "mode": "diagram", "prompt": "hi"})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s: got %d (%s)", name, rec.Code, rec.Body.String())
		}
	}
	if gen.calls.Load() != 0 {
		t.Fatal("denied requests must never call provider")
	}

	t.Run("canvas stream debits once and stores no explanation", func(t *testing.T) {
		accountID, token := createUser(authDomain.TierPlus, authDomain.StatusActive, false, 4, "2026-12")
		requestID := uuid.NewString()
		body := domain.GenerateRequest{
			RequestID: requestID, Mode: domain.ModeNodeDocs, Prompt: "Explain this",
			Nodes:           []domain.NodeInput{{ID: "selected", Label: "Boundary", Type: "rectangle"}},
			SelectedNodeIDs: []string{"selected"},
		}
		post := func() *httptest.ResponseRecorder {
			data, _ := json.Marshal(body)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/stream", bytes.NewReader(data))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			return rec
		}
		success := post()
		if success.Code != http.StatusOK || !success.Flushed || !strings.Contains(success.Body.String(), "event: update") ||
			!strings.Contains(success.Body.String(), "event: completed") || !strings.Contains(success.Body.String(), `"creditsRemaining":3`) {
			t.Fatalf("stream failed: %d %s", success.Code, success.Body.String())
		}
		var hasPayload bool
		err := pool.QueryRow(ctx, "SELECT payload_encrypted IS NOT NULL FROM ai_generation_requests WHERE user_id=$1 AND request_id=$2", accountID, requestID).Scan(&hasPayload)
		if err != nil || hasPayload {
			t.Fatalf("metadata-only receipt: payload=%t err=%v", hasPayload, err)
		}
		before := gen.calls.Load()
		if repeat := post(); repeat.Code != http.StatusConflict || gen.calls.Load() != before {
			t.Fatalf("repeat did not reconcile safely: %d %s", repeat.Code, repeat.Body.String())
		}
	})

	// Active Plus success + same-ID replay returns fresh balance without double debit
	plusID, plusTok := createUser(authDomain.TierPlus, authDomain.StatusActive, false, 10, "2026-12")
	sharedReqID := uuid.NewString()
	ok1 := postAI(plusTok, map[string]any{"requestId": sharedReqID, "mode": "diagram", "prompt": "Order flow"})
	if ok1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", ok1.Code, ok1.Body.String())
	}
	var res1 struct {
		Data domain.GenerateResponse `json:"data"`
	}
	_ = json.Unmarshal(ok1.Body.Bytes(), &res1)
	if res1.Data.CreditsRemaining != 9 {
		t.Fatalf("expected 9 credits remaining, got %d", res1.Data.CreditsRemaining)
	}

	// Two users can use the exact same requestId independently
	_, trialTok := createUser(authDomain.TierPlus, authDomain.StatusTrialing, false, 5, "2026-12")
	okTrial := postAI(trialTok, map[string]any{"requestId": sharedReqID, "mode": "diagram", "prompt": "Order flow"})
	if okTrial.Code != http.StatusOK {
		t.Fatalf("trialing user with same requestId got %d: %s", okTrial.Code, okTrial.Body.String())
	}

	// Mutate DB credits to 6 and verify replay returns current balance (6), not stale (9), without calling provider
	_, _ = pool.Exec(ctx, "UPDATE users SET ai_credits_remaining = 6 WHERE id = $1", plusID)
	callsBeforeReplay := gen.calls.Load()
	replay := postAI(plusTok, map[string]any{"requestId": sharedReqID, "mode": "diagram", "prompt": "Order flow"})
	if replay.Code != http.StatusOK {
		t.Fatalf("replay got %d: %s", replay.Code, replay.Body.String())
	}
	var replayRes struct {
		Data domain.GenerateResponse `json:"data"`
	}
	_ = json.Unmarshal(replay.Body.Bytes(), &replayRes)
	if replayRes.Data.CreditsRemaining != 6 || gen.calls.Load() != callsBeforeReplay {
		t.Fatalf("replay mismatch: credits=%d callsDelta=%d", replayRes.Data.CreditsRemaining, gen.calls.Load()-callsBeforeReplay)
	}

	// Changed body with same requestId -> 409 AI_REQUEST_CONFLICT
	conflict := postAI(plusTok, map[string]any{"requestId": sharedReqID, "mode": "diagram", "prompt": "Different prompt"})
	if conflict.Code != http.StatusConflict || !bytes.Contains(conflict.Body.Bytes(), []byte(domain.CodeRequestConflict)) {
		t.Fatalf("expected 409 conflict, got %d: %s", conflict.Code, conflict.Body.String())
	}

	// Replay payload expires after 5m -> receipt still blocks double debit (409 AI_REQUEST_EXPIRED_REPLAY)
	setClock(currentTime.Add(6 * time.Minute))
	expired := postAI(plusTok, map[string]any{"requestId": sharedReqID, "mode": "diagram", "prompt": "Order flow"})
	if expired.Code != http.StatusConflict || !bytes.Contains(expired.Body.Bytes(), []byte(domain.CodeRequestExpiredReplay)) {
		t.Fatalf("expected 409 expired replay, got %d: %s", expired.Code, expired.Body.String())
	}

	// Concurrent requests at the last credit: exactly 1 succeeds, 1 gets 402/429
	lastID, lastTok := createUser(authDomain.TierPlus, authDomain.StatusActive, false, 1, "2026-12")
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := postAI(lastTok, map[string]any{"requestId": uuid.NewString(), "mode": "diagram", "prompt": "Last credit"})
			codes <- r.Code
		}()
	}
	wg.Wait()
	close(codes)
	okCount := 0
	for code := range codes {
		if code == http.StatusOK {
			okCount++
		}
	}
	var finalCredits int
	_ = pool.QueryRow(ctx, "SELECT ai_credits_remaining FROM users WHERE id = $1", lastID).Scan(&finalCredits)
	if okCount != 1 || finalCredits != 0 {
		t.Fatalf("last credit race: okCount=%d finalCredits=%d", okCount, finalCredits)
	}

	// Month rollover grants fresh monthly credits lazily
	setClock(time.Date(2027, 1, 2, 0, 1, 0, 0, time.UTC))
	rollover := postAI(lastTok, map[string]any{"requestId": uuid.NewString(), "mode": "diagram", "prompt": "New month"})
	if rollover.Code != http.StatusOK {
		t.Fatalf("expected month rollover to succeed, got %d: %s", rollover.Code, rollover.Body.String())
	}
	var rolledCredits int
	_ = pool.QueryRow(ctx, "SELECT ai_credits_remaining FROM users WHERE id = $1", lastID).Scan(&rolledCredits)
	if rolledCredits != 9 {
		t.Fatalf("expected 9 credits after rollover debit, got %d", rolledCredits)
	}

	// Mid-flight cancellation / loss of Plus prevents debit on Complete
	lossID, lossTok := createUser(authDomain.TierPlus, authDomain.StatusActive, false, 5, "2027-01")
	gen.fn = func(context.Context, domain.ProviderRequest) (domain.ProviderResponse, error) {
		_, _ = pool.Exec(context.Background(), "UPDATE users SET subscription_status = 'canceled' WHERE id = $1", lossID)
		return domain.ProviderResponse{Content: `{"mermaid":"flowchart LR\nA-->B"}`}, nil
	}
	lost := postAI(lossTok, map[string]any{"requestId": uuid.NewString(), "mode": "diagram", "prompt": "Canceled mid-flight"})
	if lost.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on mid-flight cancellation, got %d: %s", lost.Code, lost.Body.String())
	}
	var untouched int
	_ = pool.QueryRow(ctx, "SELECT ai_credits_remaining FROM users WHERE id = $1", lossID).Scan(&untouched)
	if untouched != 5 {
		t.Fatalf("expected credits untouched on mid-flight loss, got %d", untouched)
	}
}
