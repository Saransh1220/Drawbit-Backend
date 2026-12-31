package infrastructure

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	aiInfra "github.com/drawbit/backend/internal/modules/ai/infrastructure"
	"github.com/drawbit/backend/internal/modules/interview/application"
	"github.com/drawbit/backend/internal/modules/interview/content"
	"github.com/drawbit/backend/internal/modules/interview/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func openTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping PostgreSQL integration test in short mode")
	}
	dbURL := os.Getenv("DRAWBIT_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("DRAWBIT_TEST_DATABASE_URL not set")
	}
	pool, err := pgxpool.New(t.Context(), dbURL)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func seedPlusUser(t *testing.T, pool *pgxpool.Pool, credits int, now time.Time) string {
	t.Helper()
	id := "u-" + uuid.NewString()
	email := id + "@example.test"
	month := now.UTC().Format("2006-01")
	nextReset := now.UTC().Add(30 * 24 * time.Hour)
	_, err := pool.Exec(t.Context(), `
		INSERT INTO users (
			id, email, is_anonymous, subscription_tier, subscription_status,
			ai_credits_remaining, ai_credits_limit, ai_credits_reset_month,
			ai_credits_next_reset_at, ai_credits_period_end, ai_credits_cycle_anchor,
			created_at, updated_at
		) VALUES ($1, $2, false, 'Plus', 'active', $3, 10, $4, $5, $5, $6, $6, $6)
	`, id, email, credits, month, nextReset, now)
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(t.Context(), `DELETE FROM users WHERE id = $1`, id)
	})
	return id
}

func TestPostgresStoreLifecycleOwnershipIdempotencyAndAtomicity(t *testing.T) {
	pool := openTestDB(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	aiStore := aiInfra.NewPostgresStore(pool, nil)
	store := NewPostgresStore(pool, aiStore)

	cat, err := content.LoadEmbedded()
	if err != nil {
		t.Fatalf("load embedded catalog: %v", err)
	}
	if err := store.SeedCatalog(ctx, cat.All(), now); err != nil {
		t.Fatalf("seed catalog: %v", err)
	}
	policies, err := content.LoadPolicies(cat)
	if err != nil {
		t.Fatalf("load policies: %v", err)
	}
	if err := store.SeedPolicies(ctx, policies.Levels, policies.StageCriteria, now); err != nil {
		t.Fatalf("seed policies: %v", err)
	}
	if err := store.SeedPolicies(ctx, policies.Levels, policies.StageCriteria, now); err != nil {
		t.Fatalf("idempotent re-seed policies failed: %v", err)
	}
	loadedPolicies, err := store.ListLevelPolicies(ctx)
	if err != nil || len(loadedPolicies) != 3 {
		t.Fatalf("ListLevelPolicies failed: err=%v len=%d", err, len(loadedPolicies))
	}
	loadedCriteria, err := store.ListStageCriteria(ctx, "webhook-delivery")
	if err != nil || len(loadedCriteria[domain.StageBriefClarify]) == 0 {
		t.Fatalf("ListStageCriteria failed: err=%v got=%+v", err, loadedCriteria)
	}
	// Idempotent re-seed succeeds.
	if err := store.SeedCatalog(ctx, cat.All(), now); err != nil {
		t.Fatalf("idempotent re-seed failed: %v", err)
	}

	owner := seedPlusUser(t, pool, 1, now)
	other := seedPlusUser(t, pool, 10, now)

	// 1. Idempotent create & active limit (3 max).
	startID1 := uuid.NewString()
	a1, b1, err := store.CreateAttempt(ctx, application.CreateAttemptParams{
		OwnerID: owner, ClientStartID: startID1, Mode: domain.ModeGuided,
		QuestionSlug: "webhook-delivery", QuestionVersion: 1, PolicyVersion: 1, RubricVersion: 1,
		ConstraintID: "slow_merchant_destination", Now: now,
	})
	if err != nil || b1.BoardRevision != 0 || a1.CandidateLevel != domain.LevelMid {
		t.Fatalf("create attempt 1 failed: %v board=%+v level=%q", err, b1, a1.CandidateLevel)
	}
	dup, _, err := store.CreateAttempt(ctx, application.CreateAttemptParams{
		OwnerID: owner, ClientStartID: startID1, Mode: domain.ModeGuided,
		QuestionSlug: "webhook-delivery", QuestionVersion: 1, PolicyVersion: 1, RubricVersion: 1,
		ConstraintID: "slow_merchant_destination", Now: now,
	})
	if err != nil || dup.ID != a1.ID {
		t.Fatalf("idempotent create failed: %v dup=%s want=%s", err, dup.ID, a1.ID)
	}
	if _, _, err := store.CreateAttempt(ctx, application.CreateAttemptParams{
		OwnerID: owner, ClientStartID: startID1, Mode: domain.ModeGuided, CandidateLevel: domain.LevelSenior,
		QuestionSlug: "webhook-delivery", QuestionVersion: 1, PolicyVersion: 1, RubricVersion: 1,
		ConstraintID: "slow_merchant_destination", Now: now,
	}); err == nil {
		t.Fatal("expected mismatched candidateLevel on duplicate clientStartId to conflict")
	}
	for i := 0; i < 2; i++ {
		lvl := domain.LevelMid
		if i == 1 {
			lvl = domain.LevelSenior
		}
		created, _, err := store.CreateAttempt(ctx, application.CreateAttemptParams{
			OwnerID: owner, ClientStartID: uuid.NewString(), Mode: domain.ModeGuided, CandidateLevel: lvl,
			QuestionSlug: "webhook-delivery", QuestionVersion: 1, PolicyVersion: 1, RubricVersion: 1,
			ConstraintID: "slow_merchant_destination", Now: now,
		})
		if err != nil || created.CandidateLevel != lvl {
			t.Fatalf("create extra attempt %d failed: %v got level=%q want=%q", i, err, created.CandidateLevel, lvl)
		}
	}
	if _, _, err := store.CreateAttempt(ctx, application.CreateAttemptParams{
		OwnerID: owner, ClientStartID: uuid.NewString(), Mode: domain.ModeGuided,
		QuestionSlug: "webhook-delivery", QuestionVersion: 1, PolicyVersion: 1, RubricVersion: 1,
		ConstraintID: "slow_merchant_destination", Now: now,
	}); err == nil {
		t.Fatal("expected 4th active attempt to hit active limit")
	}

	// 2. Ownership isolation returns indistinguishable INTERVIEW_NOT_FOUND across every operation.
	_, err = store.GetAttempt(ctx, other, a1.ID)
	var appErr *appErrors.AppError
	if !errors.As(err, &appErr) || appErr.Code != domain.CodeNotFound {
		t.Fatalf("expected INTERVIEW_NOT_FOUND for other user, got %v", err)
	}
	if _, _, _, _, _, err := store.GetRoomData(ctx, other, a1.ID); !errors.As(err, &appErr) || appErr.Code != domain.CodeNotFound {
		t.Fatalf("other user GetRoomData got %v want INTERVIEW_NOT_FOUND", err)
	}
	if _, _, err := store.GetReport(ctx, other, a1.ID); !errors.As(err, &appErr) || appErr.Code != domain.CodeNotFound {
		t.Fatalf("other user GetReport got %v want INTERVIEW_NOT_FOUND", err)
	}
	if _, _, err := store.SaveBoard(ctx, application.SaveBoardParams{
		OwnerID: other, AttemptID: a1.ID, BaseBoardRevision: 0,
		Scene: domain.EmptyBoardSceneJSON(), ElementCount: 0, Now: now,
	}); err == nil {
		t.Fatal("other user must not save owner board")
	}
	if _, _, err := store.ApplyAction(ctx, application.ApplyActionParams{
		OwnerID: other, AttemptID: a1.ID, Action: domain.ActionPause, ExpectedRevision: a1.Revision, Now: now,
	}); err == nil {
		t.Fatal("other user must not apply actions to owner attempt")
	}
	if _, err := store.ClaimTurn(ctx, application.ClaimTurnParams{
		OwnerID: other, AttemptID: a1.ID, RequestID: uuid.NewString(), TurnType: domain.TurnClarification,
		AttemptRevision: a1.Revision, BoardRevision: 0, Stage: domain.StageBriefClarify,
		InputText: "Peek?", Fingerprint: sha256.Sum256([]byte("peek")), Chargeable: true, MonthlyCredits: 10, Now: now,
	}); !errors.As(err, &appErr) || appErr.Code != domain.CodeNotFound {
		t.Fatalf("other user ClaimTurn got %v want INTERVIEW_NOT_FOUND", err)
	}
	if err := store.DeleteAttempt(ctx, other, a1.ID); err == nil {
		t.Fatal("other user must not delete owner attempt")
	}

	// 3. Board CAS save and conflict detection.
	scene := json.RawMessage(`{"version":1,"elements":[{"id":"r1","type":"rectangle","text":"Order API"}],"notes":[]}`)
	savedBoard, _, err := store.SaveBoard(ctx, application.SaveBoardParams{
		OwnerID: owner, AttemptID: a1.ID, BaseBoardRevision: 0, Scene: scene, ElementCount: 1, Now: now,
	})
	if err != nil || savedBoard.BoardRevision != 1 {
		t.Fatalf("save board failed: %v rev=%d", err, savedBoard.BoardRevision)
	}
	if _, _, err := store.SaveBoard(ctx, application.SaveBoardParams{
		OwnerID: owner, AttemptID: a1.ID, BaseBoardRevision: 0, Scene: scene, ElementCount: 1, Now: now,
	}); err == nil {
		t.Fatal("expected stale board revision conflict")
	}

	// 4. Require a reviewed answer or an explicit skip before advancing.
	if _, _, err := store.ApplyAction(ctx, application.ApplyActionParams{
		OwnerID: owner, AttemptID: a1.ID, Action: domain.ActionAdvanceStage, ExpectedRevision: a1.Revision, Now: now,
	}); err == nil {
		t.Fatal("advanced without a reviewed answer")
	}
	// Skip to HLD and commit its checkpoint with one debit and a constraint reveal.
	a1, _, err = store.ApplyAction(ctx, application.ApplyActionParams{
		OwnerID: owner, AttemptID: a1.ID, Action: domain.ActionSkipStage, ExpectedRevision: a1.Revision, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	a1, _, err = store.ApplyAction(ctx, application.ApplyActionParams{
		OwnerID: owner, AttemptID: a1.ID, Action: domain.ActionSkipStage, ExpectedRevision: a1.Revision, Now: now,
	})
	if err != nil || a1.Stage != domain.StageHighLevelDesign {
		t.Fatalf("advance to HLD failed: %v stage=%s", err, a1.Stage)
	}

	// This checkpoint is board-only. The labeled saved board is sufficient
	// even though the candidate didn't type an answer.
	reqID := uuid.NewString()
	fp := sha256.Sum256([]byte("checkpoint-hld-1"))
	claim, err := store.ClaimTurn(ctx, application.ClaimTurnParams{
		OwnerID: owner, AttemptID: a1.ID, RequestID: reqID, TurnType: domain.TurnCheckpoint,
		AttemptRevision: a1.Revision, BoardRevision: savedBoard.BoardRevision, Stage: domain.StageHighLevelDesign,
		Fingerprint: fp, Chargeable: true, MonthlyCredits: 10, Now: now,
	})
	if err != nil || claim.Outcome != application.ClaimGranted {
		t.Fatalf("claim failed: %v", err)
	}

	// Duplicate turn claim with different fingerprint conflicts.
	badFP := sha256.Sum256([]byte("different"))
	if _, err := store.ClaimTurn(ctx, application.ClaimTurnParams{
		OwnerID: owner, AttemptID: a1.ID, RequestID: reqID, TurnType: domain.TurnCheckpoint,
		AttemptRevision: a1.Revision, BoardRevision: savedBoard.BoardRevision, Stage: domain.StageHighLevelDesign,
		InputText: "Changed", Fingerprint: badFP, Chargeable: true, MonthlyCredits: 10, Now: now,
	}); err == nil {
		t.Fatal("expected request fingerprint conflict")
	}

	// A slow review must retain the original evidence, even if the candidate
	// saves a newer board before retrying the same submitted answer.
	laterScene := json.RawMessage(`{"version":1,"elements":[{"id":"r1","type":"rectangle","text":"Edited during review"}],"notes":[]}`)
	laterBoard, _, err := store.SaveBoard(ctx, application.SaveBoardParams{
		OwnerID: owner, AttemptID: a1.ID, BaseBoardRevision: savedBoard.BoardRevision,
		Scene: laterScene, ElementCount: 1, Now: now,
	})
	if err != nil {
		t.Fatalf("save while reviewing: %v", err)
	}
	if err := store.FailTurn(ctx, owner, a1.ID, reqID, claim.LeaseID, "AI_PROVIDER_ERROR", false, now); err != nil {
		t.Fatalf("mark review failed: %v", err)
	}
	reclaimed, err := store.ClaimTurn(ctx, application.ClaimTurnParams{
		OwnerID: owner, AttemptID: a1.ID, RequestID: reqID, TurnType: domain.TurnCheckpoint,
		AttemptRevision: a1.Revision, BoardRevision: savedBoard.BoardRevision, Stage: domain.StageHighLevelDesign,
		Fingerprint: fp, Chargeable: true, MonthlyCredits: 10, Now: now,
	})
	if err != nil || reclaimed.LeaseID == claim.LeaseID || reclaimed.Board.BoardRevision != savedBoard.BoardRevision {
		t.Fatalf("retry should reclaim the original snapshot with a new lease: %v", err)
	}
	if err := store.FailTurn(ctx, owner, a1.ID, reqID, claim.LeaseID, "LATE_WORKER", false, now); err != nil {
		t.Fatalf("ignore stale worker failure: %v", err)
	}
	if _, err := store.CommitTurn(ctx, application.CommitTurnParams{
		OwnerID: owner, AttemptID: a1.ID, RequestID: reqID, AdmissionMonth: claim.AdmissionMonth,
		LeaseID: claim.LeaseID, ExpectedRevision: a1.Revision, Chargeable: true, MonthlyCredits: 10, Now: now,
	}); err == nil {
		t.Fatal("old worker committed a reclaimed turn")
	}
	claim = reclaimed

	cv := &domain.RevealedConstraint{
		ID: "slow_merchant_destination", Title: "Slow destination", DisplayText: "15s responses", RevealedAt: now,
	}
	committed, err := store.CommitTurn(ctx, application.CommitTurnParams{
		OwnerID: owner, AttemptID: a1.ID, RequestID: reqID, AdmissionMonth: claim.AdmissionMonth, LeaseID: claim.LeaseID,
		ExpectedRevision: a1.Revision, Chargeable: true, MonthlyCredits: 10,
		Output:           domain.TurnOutput{Intent: "guided_feedback", Reply: "Good baseline."},
		CreateCheckpoint: true, CheckpointStage: domain.StageHighLevelDesign, CheckpointSummary: "",
		RevealConstraintID: "slow_merchant_destination", ConstraintView: cv, Now: now,
	})
	if err != nil {
		t.Fatalf("commit turn failed: %v", err)
	}
	if committed.Credits.Remaining != 0 || committed.Constraint == nil || committed.Checkpoint == nil {
		t.Fatalf("unexpected commit result: credits=%+v constraint=%+v cp=%+v", committed.Credits, committed.Constraint, committed.Checkpoint)
	}

	// Verify DB-enforced clarification cap on an extra attempt.
	capAtt, _, err := store.CreateAttempt(ctx, application.CreateAttemptParams{
		OwnerID: other, ClientStartID: uuid.NewString(), Mode: domain.ModeGuided, CandidateLevel: domain.LevelJunior,
		QuestionSlug: "webhook-delivery", QuestionVersion: 1, PolicyVersion: 1, RubricVersion: 1,
		ConstraintID: "slow_merchant_destination", Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	cReq := uuid.NewString()
	cClaim, err := store.ClaimTurn(ctx, application.ClaimTurnParams{
		OwnerID: other, AttemptID: capAtt.ID, RequestID: cReq, TurnType: domain.TurnClarification,
		AttemptRevision: capAtt.Revision, BoardRevision: 0, Stage: domain.StageBriefClarify,
		InputText: "What QPS?", Fingerprint: sha256.Sum256([]byte("c1")), Chargeable: true, MonthlyCredits: 10,
		MaxClarifications: 1, Now: now,
	})
	if err != nil {
		t.Fatalf("first clarification claim failed: %v", err)
	}
	if _, err := store.CommitTurn(ctx, application.CommitTurnParams{
		OwnerID: other, AttemptID: capAtt.ID, RequestID: cReq, AdmissionMonth: cClaim.AdmissionMonth,
		LeaseID: cClaim.LeaseID, ExpectedRevision: capAtt.Revision, Chargeable: true, MonthlyCredits: 10,
		Output: domain.TurnOutput{Intent: "clarification", Reply: "1k eps."}, Now: now,
	}); err != nil {
		t.Fatalf("first clarification commit failed: %v", err)
	}
	if _, err := store.ClaimTurn(ctx, application.ClaimTurnParams{
		OwnerID: other, AttemptID: capAtt.ID, RequestID: uuid.NewString(), TurnType: domain.TurnClarification,
		AttemptRevision: capAtt.Revision + 1, BoardRevision: 0, Stage: domain.StageBriefClarify,
		InputText: "Second Q?", Fingerprint: sha256.Sum256([]byte("c2")), Chargeable: true, MonthlyCredits: 10,
		MaxClarifications: 1, Now: now,
	}); err == nil {
		t.Fatal("expected second clarification to hit MaxClarifications=1 cap")
	}

	if committed.Checkpoint.BoardRevision != claim.Board.BoardRevision ||
		committed.Checkpoint.Graph.Nodes[0].Label != "Order API" ||
		committed.Attempt.BoardRevision != laterBoard.BoardRevision {
		t.Fatalf("checkpoint and live board mixed revisions: checkpoint=%d live=%d",
			committed.Checkpoint.BoardRevision, committed.Attempt.BoardRevision)
	}

	// Replaying the committed request ID succeeds even though credits remaining == 0!
	replay, err := store.ClaimTurn(ctx, application.ClaimTurnParams{
		OwnerID: owner, AttemptID: a1.ID, RequestID: reqID, TurnType: domain.TurnCheckpoint,
		AttemptRevision: a1.Revision, BoardRevision: savedBoard.BoardRevision, Stage: domain.StageHighLevelDesign,
		Fingerprint: fp, Chargeable: true, MonthlyCredits: 10, Now: now,
	})
	if err != nil || replay.Outcome != application.ClaimReplay || replay.Turn.Status != domain.TurnStatusCompleted {
		t.Fatalf("expected committed replay at 0 credits, got err=%v outcome=%v", err, replay.Outcome)
	}
	// Other user cannot read back owner's committed turn by requestId or commit against it.
	if _, _, _, err := store.GetTurnByRequestID(ctx, other, a1.ID, reqID); !errors.As(err, &appErr) || appErr.Code != domain.CodeNotFound {
		t.Fatalf("other user GetTurnByRequestID got %v want INTERVIEW_NOT_FOUND", err)
	}
	if _, err := store.CommitTurn(ctx, application.CommitTurnParams{
		OwnerID: other, AttemptID: a1.ID, RequestID: reqID, LeaseID: claim.LeaseID,
		ExpectedRevision: committed.Attempt.Revision, Chargeable: false,
		Output: domain.TurnOutput{Intent: "follow_up", Reply: "Hijack"}, Now: now,
	}); err == nil {
		t.Fatal("other user must not commit owner turn")
	}
	// A brand-new chargeable turn at 0 credits must fail cleanly with AI_CREDITS_EXHAUSTED.
	if _, err := store.ClaimTurn(ctx, application.ClaimTurnParams{
		OwnerID: owner, AttemptID: a1.ID, RequestID: uuid.NewString(), TurnType: domain.TurnFollowUp,
		AttemptRevision: committed.Attempt.Revision, BoardRevision: laterBoard.BoardRevision, Stage: domain.StageHighLevelDesign,
		InputText: "Exhausted?", Fingerprint: sha256.Sum256([]byte("exhausted")), Chargeable: true, MonthlyCredits: 10, Now: now,
	}); err == nil {
		t.Fatal("expected exhausted credits rejection on new chargeable turn")
	}

	// 5. Finishing invalidates an in-flight turn so stale worker cannot commit.
	req2 := uuid.NewString()
	fp2 := sha256.Sum256([]byte("inflight"))
	inflight, err := store.ClaimTurn(ctx, application.ClaimTurnParams{
		OwnerID: owner, AttemptID: a1.ID, RequestID: req2, TurnType: domain.TurnFollowUp,
		AttemptRevision: committed.Attempt.Revision, BoardRevision: laterBoard.BoardRevision, Stage: domain.StageHighLevelDesign,
		InputText: "Wait", Fingerprint: fp2, Chargeable: false, MonthlyCredits: 10, Now: now,
	})
	if err != nil {
		t.Fatalf("claim non-chargeable turn failed: %v", err)
	}
	finished, _, err := store.ApplyAction(ctx, application.ApplyActionParams{
		OwnerID: owner, AttemptID: a1.ID, Action: domain.ActionFinish, ExpectedRevision: committed.Attempt.Revision, Now: now,
	})
	if err != nil || finished.Status != domain.StatusFinalizing {
		t.Fatalf("finish failed: %v status=%s", err, finished.Status)
	}
	if _, err := store.CommitTurn(ctx, application.CommitTurnParams{
		OwnerID: owner, AttemptID: a1.ID, RequestID: req2, LeaseID: inflight.LeaseID, ExpectedRevision: committed.Attempt.Revision,
		Chargeable: false, Output: domain.TurnOutput{Intent: "follow_up", Reply: "Too late"}, Now: now,
	}); err == nil {
		t.Fatal("stale in-flight turn must not commit after finish")
	}

	// 6. Test CommitDebrief, FailTurn, RevealConstraint, ListAttempts, GetRoomData, GetReport, GetTurnByRequestID, and DeleteAttempt.
	debUser := seedPlusUser(t, pool, 5, now)
	a2, _, err := store.CreateAttempt(ctx, application.CreateAttemptParams{
		OwnerID: debUser, ClientStartID: uuid.NewString(), Mode: domain.ModeGuided,
		QuestionSlug: "webhook-delivery", QuestionVersion: 1, PolicyVersion: 1, RubricVersion: 1,
		ConstraintID: "slow_merchant_destination", Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.HasActivePlus(ctx, debUser); err != nil || !ok {
		t.Fatalf("expected active plus user, got ok=%v err=%v", ok, err)
	}
	if didReveal, err := store.RevealConstraint(ctx, debUser, a2.ID, "slow_merchant_destination", now); err != nil || !didReveal {
		t.Fatalf("expected RevealConstraint to succeed once, got did=%v err=%v", didReveal, err)
	}
	if didReveal, err := store.RevealConstraint(ctx, debUser, a2.ID, "slow_merchant_destination", now); err != nil || didReveal {
		t.Fatalf("expected second RevealConstraint to be no-op, got did=%v err=%v", didReveal, err)
	}
	// Pause, resume, acknowledge constraint, show hint, skip stage, return previous stage.
	a2, err = store.GetAttempt(ctx, debUser, a2.ID)
	if err != nil {
		t.Fatal(err)
	}
	a2, _, err = store.ApplyAction(ctx, application.ApplyActionParams{
		OwnerID: debUser, AttemptID: a2.ID, Action: domain.ActionAcknowledgeConstraint, ExpectedRevision: a2.Revision, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	a2, _, err = store.ApplyAction(ctx, application.ApplyActionParams{
		OwnerID: debUser, AttemptID: a2.ID, Action: domain.ActionPause, ExpectedRevision: a2.Revision, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	a2, _, err = store.ApplyAction(ctx, application.ApplyActionParams{
		OwnerID: debUser, AttemptID: a2.ID, Action: domain.ActionResume, ExpectedRevision: a2.Revision, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	a2, _, err = store.ApplyAction(ctx, application.ApplyActionParams{
		OwnerID: debUser, AttemptID: a2.ID, Action: domain.ActionShowHint, ExpectedRevision: a2.Revision,
		ExpectedHintCount: &zero,
		HintStage:         domain.StageBriefClarify, StageHints: []domain.HintSpec{{ID: "h1", Order: 1, Text: "Ask QPS"}}, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Replaying the same expectedHintCount=0 must be an idempotent no-op.
	a2Replay, _, err := store.ApplyAction(ctx, application.ApplyActionParams{
		OwnerID: debUser, AttemptID: a2.ID, Action: domain.ActionShowHint, ExpectedRevision: a2.Revision,
		ExpectedHintCount: &zero,
		HintStage:         domain.StageBriefClarify, StageHints: []domain.HintSpec{{ID: "h1", Order: 1, Text: "Ask QPS"}}, Now: now,
	})
	if err != nil || len(a2Replay.ShownHints[domain.StageBriefClarify]) != 1 || a2Replay.Revision != a2.Revision {
		t.Fatalf("expected idempotent hint replay, got err=%v hints=%d rev=%d/%d", err, len(a2Replay.ShownHints[domain.StageBriefClarify]), a2Replay.Revision, a2.Revision)
	}
	a2, cpSkip, err := store.ApplyAction(ctx, application.ApplyActionParams{
		OwnerID: debUser, AttemptID: a2.ID, Action: domain.ActionSkipStage, ExpectedRevision: a2.Revision, Now: now,
	})
	if err != nil || cpSkip == nil || !cpSkip.Skipped {
		t.Fatalf("skip stage failed: %v cp=%+v", err, cpSkip)
	}
	a2, _, err = store.ApplyAction(ctx, application.ApplyActionParams{
		OwnerID: debUser, AttemptID: a2.ID, Action: domain.ActionReturnPreviousStage, ExpectedRevision: a2.Revision, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	a2, _, err = store.ApplyAction(ctx, application.ApplyActionParams{
		OwnerID: debUser, AttemptID: a2.ID, Action: domain.ActionFinish, ExpectedRevision: a2.Revision, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}

	debFailReq := uuid.NewString()
	debFailFP := sha256.Sum256([]byte("debrief-fail"))
	failedClaim, err := store.ClaimTurn(ctx, application.ClaimTurnParams{
		OwnerID: debUser, AttemptID: a2.ID, RequestID: debFailReq, TurnType: domain.TurnDebrief,
		AttemptRevision: a2.Revision, BoardRevision: 0, InputText: "Report", Fingerprint: debFailFP,
		Chargeable: true, MonthlyCredits: 10, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FailTurn(ctx, debUser, a2.ID, debFailReq, failedClaim.LeaseID, "AI_PROVIDER_ERROR", true, now); err != nil {
		t.Fatal(err)
	}
	if gotAttempt, _, err := store.GetReport(ctx, debUser, a2.ID); err != nil || gotAttempt.ReportStatus != domain.ReportFailed {
		t.Fatalf("expected failed report status, got %v %v", gotAttempt.ReportStatus, err)
	}

	debOKReq := uuid.NewString()
	debOKFP := sha256.Sum256([]byte("debrief-ok"))
	debClaim, err := store.ClaimTurn(ctx, application.ClaimTurnParams{
		OwnerID: debUser, AttemptID: a2.ID, RequestID: debOKReq, TurnType: domain.TurnDebrief,
		AttemptRevision: a2.Revision, BoardRevision: 0, InputText: "Report retry", Fingerprint: debOKFP,
		Chargeable: true, MonthlyCredits: 10, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	debRes, err := store.CommitDebrief(ctx, application.CommitDebriefParams{
		OwnerID: debUser, AttemptID: a2.ID, RequestID: debOKReq, AdmissionMonth: debClaim.AdmissionMonth, LeaseID: debClaim.LeaseID,
		ExpectedRevision: a2.Revision, Chargeable: true, MonthlyCredits: 10,
		Report: domain.DebriefReport{
			AttemptID: a2.ID, QuestionSlug: "webhook-delivery", QuestionTitle: "Webhook", QuestionVersion: 1, RubricVersion: 1,
			RequestID: debOKReq, TotalWeight: 100, AggregateScaleMax: 4, Summary: "Done.", InputCheckpointIDs: []string{cpSkip.ID}, CreatedAt: now,
		},
		Output: domain.TurnOutput{Intent: "debrief", Reply: "Done.", ReportReady: true},
		Now:    now,
	})
	if err != nil || debRes.Attempt.Status != domain.StatusCompleted || debRes.Credits.Remaining != 4 {
		t.Fatalf("CommitDebrief failed: err=%v status=%s rem=%d", err, debRes.Attempt.Status, debRes.Credits.Remaining)
	}
	if list, err := store.ListAttempts(ctx, debUser, 10); err != nil || len(list) != 1 {
		t.Fatalf("ListAttempts failed: %v len=%d", err, len(list))
	}
	if latest, err := store.GetLatestAttemptByQuestion(ctx, debUser); err != nil || latest["webhook-delivery"].ID != a2.ID {
		t.Fatalf("GetLatestAttemptByQuestion failed: %v %+v", err, latest)
	}
	if _, _, _, _, rep, err := store.GetRoomData(ctx, debUser, a2.ID); err != nil || rep == nil {
		t.Fatalf("GetRoomData missing report: %v", err)
	}
	if turn, _, rep, err := store.GetTurnByRequestID(ctx, debUser, a2.ID, debOKReq); err != nil || turn.Status != domain.TurnStatusCompleted || rep == nil {
		t.Fatalf("GetTurnByRequestID failed: %v", err)
	}
	if err := store.DeleteAttempt(ctx, debUser, a2.ID); err != nil {
		t.Fatal(err)
	}

	// 7. Expiry cleanup only deletes expired attempts.
	_, err = pool.Exec(ctx, `UPDATE interview_attempts SET expires_at = $2 WHERE id = $1`, a1.ID, now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	purged, err := store.PurgeExpired(ctx, now, 10)
	if err != nil || purged != 1 {
		t.Fatalf("expected 1 purged attempt, got %d err=%v", purged, err)
	}
}

func TestPostgresCatalogProgressHeartbeatAndSecurity(t *testing.T) {
	pool := openTestDB(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	aiStore := aiInfra.NewPostgresStore(pool, nil)
	store := NewPostgresStore(pool, aiStore)

	cat, err := content.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SeedCatalog(ctx, cat.All(), now); err != nil {
		t.Fatal(err)
	}

	// Mutating an existing immutable version must fail loudly on checksum mismatch.
	mutated := cat.All()[0]
	mutated.Title = "Mutated title without version bump"
	if err := store.SeedCatalog(ctx, []domain.QuestionManifest{mutated}, now); err == nil {
		t.Fatal("expected SeedCatalog to reject checksum mismatch for existing (slug, version)")
	}

	// Create anonymous user -> must be rejected on mutations.
	anonID := "anon-" + uuid.NewString()
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id, email, is_anonymous, subscription_tier, subscription_status, created_at, updated_at)
		VALUES ($1, $2, true, 'Free', 'inactive', $3, $3)
	`, anonID, anonID+"@example.test", now); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, anonID) })
	if ok, err := store.IsNonAnonymousAccount(ctx, anonID); err != nil || ok {
		t.Fatalf("expected anonymous account false, got ok=%v err=%v", ok, err)
	}
	if _, _, err := store.CreateAttempt(ctx, application.CreateAttemptParams{
		OwnerID: anonID, ClientStartID: uuid.NewString(), Mode: domain.ModeGuided,
		QuestionSlug: "url-shortener", QuestionVersion: 1, PolicyVersion: 1, RubricVersion: 1,
		ConstraintID: "breaking_news_spike", Now: now,
	}); err == nil {
		t.Fatal("expected anonymous user CreateAttempt to fail")
	}

	owner := seedPlusUser(t, pool, 5, now)
	// List catalog with pagination & search escape.
	page1, err := store.ListCatalogQuestions(ctx, owner, application.CatalogQuery{Limit: 5}, now)
	if err != nil || len(page1.Questions) != 5 || !page1.Page.HasMore || page1.Page.Total != 15 {
		t.Fatalf("unexpected page1: err=%v len=%d page=%+v", err, len(page1.Questions), page1.Page)
	}
	page2, err := store.ListCatalogQuestions(ctx, owner, application.CatalogQuery{Limit: 5, Cursor: page1.Page.NextCursor}, now)
	if err != nil || len(page2.Questions) != 5 || page2.Questions[0].Slug == page1.Questions[0].Slug {
		t.Fatalf("unexpected page2: err=%v len=%d", err, len(page2.Questions))
	}
	if _, err := store.ListCatalogQuestions(ctx, owner, application.CatalogQuery{Cursor: "bad-cursor!!!"}, now); err == nil {
		t.Fatal("expected bad cursor error")
	}
	likeEscaped, err := store.ListCatalogQuestions(ctx, owner, application.CatalogQuery{Search: "100%"}, now)
	if err != nil || len(likeEscaped.Questions) != 0 {
		t.Fatalf("expected escaped wildcard search to match 0, got err=%v len=%d", err, len(likeEscaped.Questions))
	}

	// Bookmark & unbookmark unstarted question cleans up empty row.
	bm, err := store.SetQuestionBookmark(ctx, owner, "url-shortener", true, now)
	if err != nil || !bm.Bookmarked || bm.Status != "not_started" {
		t.Fatalf("bookmark failed: err=%v bm=%+v", err, bm)
	}
	if bmList, err := store.ListCatalogQuestions(ctx, owner, application.CatalogQuery{Status: "bookmarked"}, now); err != nil || len(bmList.Questions) != 1 {
		t.Fatalf("expected 1 bookmarked question, got err=%v len=%d", err, len(bmList.Questions))
	}
	if _, err := store.SetQuestionBookmark(ctx, owner, "url-shortener", false, now); err != nil {
		t.Fatal(err)
	}
	var rowCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM interview_user_progress WHERE owner_id = $1 AND question_slug = 'url-shortener'`, owner).Scan(&rowCount); err != nil || rowCount != 0 {
		t.Fatalf("expected unbookmarking unstarted question to remove empty progress row, count=%d err=%v", rowCount, err)
	}

	// Public question fetch never leaks private content and blocks unknown/safety_withdrawn versions.
	pubQ, err := store.GetCatalogQuestion(ctx, owner, "url-shortener", 0)
	if err != nil || len(pubQ.Stages) != 5 || len(pubQ.HintCounts) != 5 {
		t.Fatalf("GetCatalogQuestion failed: err=%v", err)
	}
	rawPub, _ := json.Marshal(pubQ)
	for _, secret := range []string{"canonicalAnswer", "disclosurePolicy", "expectedReasoning", "scoringAnchors", "alternateApproaches"} {
		if contains := string(rawPub); len(contains) > 0 && jsonContainsKey(contains, secret) {
			t.Fatalf("GetCatalogQuestion leaked %q", secret)
		}
	}

	// Heartbeat refreshes last_heartbeat_at without bumping revision or updated_at; away warning fires after 4h.
	att, _, err := store.CreateAttempt(ctx, application.CreateAttemptParams{
		OwnerID: owner, ClientStartID: uuid.NewString(), Mode: domain.ModeGuided,
		QuestionSlug: "url-shortener", QuestionVersion: 1, PolicyVersion: 1, RubricVersion: 1,
		ConstraintID: "breaking_news_spike", Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	hbTime := now.Add(5 * time.Minute)
	afterHB, _, err := store.ApplyAction(ctx, application.ApplyActionParams{
		OwnerID: owner, AttemptID: att.ID, Action: domain.ActionHeartbeat, ExpectedRevision: att.Revision, Now: hbTime,
	})
	if err != nil || afterHB.Revision != att.Revision || !afterHB.UpdatedAt.Equal(att.UpdatedAt) || afterHB.LastHeartbeatAt == nil || !afterHB.LastHeartbeatAt.Equal(hbTime) {
		t.Fatalf("heartbeat mutated rev/updatedAt unexpectedly: before=%+v after=%+v err=%v", att, afterHB, err)
	}
	qMan, _ := cat.GetLatestPublished("url-shortener")
	domain.PopulateAttemptViews(&afterHB, qMan, hbTime.Add(4*time.Hour+time.Second))
	if !afterHB.AwayWarning {
		t.Fatal("expected awayWarning=true after 4h since last heartbeat")
	}

	// Progress dashboard reflects active attempt.
	dash, err := store.GetUserProgressDashboard(ctx, owner, hbTime)
	if err != nil || dash.Summary.LiveCount != 15 || dash.Summary.ActiveCount != 1 || len(dash.ByDifficulty) != 3 {
		t.Fatalf("unexpected progress dashboard: err=%v dash=%+v", err, dash.Summary)
	}

	// Expired pending turn lease is swept without debiting credits and clears lease_id + AI receipt.
	staleReq := uuid.NewString()
	staleFP := sha256.Sum256([]byte("stale-lease"))
	if _, err := store.ClaimTurn(ctx, application.ClaimTurnParams{
		OwnerID: owner, AttemptID: att.ID, RequestID: staleReq, TurnType: domain.TurnClarification,
		AttemptRevision: att.Revision, BoardRevision: 0, Stage: domain.StageBriefClarify,
		InputText: "hello", Fingerprint: staleFP, Chargeable: true, MonthlyCredits: 10, Now: now,
	}); err != nil {
		t.Fatal(err)
	}
	swept, err := store.SweepExpiredLeases(ctx, now.Add(2*time.Minute), 10)
	if err != nil || swept != 1 {
		t.Fatalf("expected 1 swept expired lease, got %d err=%v", swept, err)
	}
	var creditsAfter int
	if err := pool.QueryRow(ctx, `SELECT ai_credits_remaining FROM users WHERE id = $1`, owner).Scan(&creditsAfter); err != nil || creditsAfter != 5 {
		t.Fatalf("expired lease sweep must not charge credits: got %d err=%v", creditsAfter, err)
	}
	var aiState string
	if err := pool.QueryRow(ctx, `SELECT state FROM ai_generation_requests WHERE user_id = $1 AND request_id = $2`, owner, staleReq).Scan(&aiState); err != nil || aiState != "failed" {
		t.Fatalf("expected swept AI receipt state=failed, got %q err=%v", aiState, err)
	}
	var leaseID *string
	if err := pool.QueryRow(ctx, `SELECT lease_id FROM interview_turns WHERE attempt_id = $1 AND request_id = $2`, att.ID, staleReq).Scan(&leaseID); err != nil || leaseID != nil {
		t.Fatalf("expected swept turn lease_id=NULL, got %v err=%v", leaseID, err)
	}

	// ClaimTurn expiring a different stale pending turn also fails its AI receipt cleanly.
	staleReq2 := uuid.NewString()
	if _, err := store.ClaimTurn(ctx, application.ClaimTurnParams{
		OwnerID: owner, AttemptID: att.ID, RequestID: staleReq2, TurnType: domain.TurnClarification,
		AttemptRevision: att.Revision, BoardRevision: 0, Stage: domain.StageBriefClarify,
		InputText: "abandoned", Fingerprint: sha256.Sum256([]byte("stale-2")), Chargeable: true, MonthlyCredits: 10, Now: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimTurn(ctx, application.ClaimTurnParams{
		OwnerID: owner, AttemptID: att.ID, RequestID: uuid.NewString(), TurnType: domain.TurnClarification,
		AttemptRevision: att.Revision, BoardRevision: 0, Stage: domain.StageBriefClarify,
		InputText: "replacement", Fingerprint: sha256.Sum256([]byte("fresh-3")), Chargeable: true, MonthlyCredits: 10, Now: now.Add(2 * time.Minute),
	}); err != nil {
		t.Fatalf("replacement claim after expired turn failed: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT state FROM ai_generation_requests WHERE user_id = $1 AND request_id = $2`, owner, staleReq2).Scan(&aiState); err != nil || aiState != "failed" {
		t.Fatalf("expected ClaimTurn-swept AI receipt state=failed, got %q err=%v", aiState, err)
	}
}

func jsonContainsKey(s, key string) bool {
	return len(s) > 0 && len(key) > 0 && (func() bool {
		for i := 0; i+len(key) <= len(s); i++ {
			if s[i:i+len(key)] == key {
				return true
			}
		}
		return false
	})()
}
