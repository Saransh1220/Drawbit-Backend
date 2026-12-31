package interfaces

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	aiDomain "github.com/drawbit/backend/internal/modules/ai/domain"
	auth "github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/drawbit/backend/internal/modules/interview/application"
	"github.com/drawbit/backend/internal/modules/interview/content"
	"github.com/drawbit/backend/internal/modules/interview/domain"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type memGen struct {
	reply string
	idx   int
}

func (g *memGen) StreamTools(_ context.Context, req aiDomain.ProviderRequest, emit func(aiDomain.ProviderStreamEvent) error) (aiDomain.ProviderResponse, error) {
	if req.ForcedToolName == "submit_debrief" || len(req.Tools) == 1 && req.Tools[0].Name == "submit_debrief" || strings.Contains(req.Messages[0].Content, "coaching debrief") {
		args := `{"summary":"Solid webhook design.","criteria":[{"dimensionId":"framing_priorities","rating":"meets_target","reason":"Separated purchase.","evidenceRefs":[]},{"dimensionId":"delivery_architecture_data","rating":"meets_target","reason":"Durable queue.","evidenceRefs":[]},{"dimensionId":"slow_destinations_recovery","rating":"not_observed","reason":"Skipped.","evidenceRefs":[]},{"dimensionId":"communication_tradeoffs","rating":"meets_target","reason":"Clear trade-off.","evidenceRefs":[]}],"strengths":[{"title":"Decoupled","detail":"Async queue.","evidenceRefs":[]}],"gaps":[],"tradeOffs":[],"nextTargets":[{"kind":"board_experiment","title":"Add quarantine lane","description":"Isolate slow merchants."}],"unavailableEvidence":[]}`
		return aiDomain.ProviderResponse{FinishReason: "tool_calls", ToolCalls: []aiDomain.ToolCall{{ID: "d1", Name: "submit_debrief", Arguments: args}}}, nil
	}
	g.idx++
	if g.idx == 1 && req.ForcedToolName == "" {
		return aiDomain.ProviderResponse{
			FinishReason: "tool_calls",
			ToolCalls: []aiDomain.ToolCall{
				{ID: "r1", Name: "read_board_evidence", Arguments: `{"refs":["n1"]}`},
				{ID: "r2", Name: "read_recent_checkpoints", Arguments: `{"limit":3}`},
				{ID: "r3", Name: "lookup_interview_fact", Arguments: `{"topics":["volume"]}`},
			},
		}, nil
	}
	_ = emit(aiDomain.ProviderStreamEvent{Kind: "tool_start", ToolName: "submit_interviewer_turn"})
	return aiDomain.ProviderResponse{
		FinishReason: "tool_calls",
		ToolCalls: []aiDomain.ToolCall{{
			ID:        "f1",
			Name:      "submit_interviewer_turn",
			Arguments: `{"intent":"guided_feedback","reply":"` + g.reply + `","evidenceRefs":["n1"]}`,
		}},
	}, nil
}

type memLimiter struct{}

func (memLimiter) Acquire(context.Context, string) (func(), time.Duration, error) {
	return func() {}, 0, nil
}

type memStore struct {
	attempts    map[string]domain.Attempt
	boards      map[string]domain.Board
	checkpoints map[string][]domain.Checkpoint
	turns       map[string][]domain.Turn
	reports     map[string]domain.DebriefReport
	bookmarks   map[string]bool
	cat         *content.Catalog
}

func newMemStore() *memStore {
	cat, _ := content.LoadEmbedded()
	return &memStore{
		attempts:    map[string]domain.Attempt{},
		boards:      map[string]domain.Board{},
		checkpoints: map[string][]domain.Checkpoint{},
		turns:       map[string][]domain.Turn{},
		reports:     map[string]domain.DebriefReport{},
		bookmarks:   map[string]bool{},
		cat:         cat,
	}
}

func (s *memStore) SeedCatalog(context.Context, []domain.QuestionManifest, time.Time) error {
	return nil
}
func (s *memStore) SeedPolicies(context.Context, []domain.LevelPolicy, map[string]map[domain.Stage][]domain.StageCriterion, time.Time) error {
	return nil
}
func (s *memStore) ListLevelPolicies(context.Context) ([]domain.LevelPolicy, error) {
	return nil, nil
}
func (s *memStore) ListStageCriteria(context.Context, string) (map[domain.Stage][]domain.StageCriterion, error) {
	return nil, nil
}
func (s *memStore) ListCatalogQuestions(_ context.Context, ownerID string, q application.CatalogQuery, _ time.Time) (application.CatalogListResult, error) {
	items := s.cat.ListPublished(content.QuestionQuery{
		Search: q.Search, Difficulty: q.Difficulty, Topic: q.Topic, MaxMinutes: q.MaxMinutes,
	})
	out := make([]domain.PublicQuestionSummary, 0, len(items))
	for _, m := range items {
		bm := s.bookmarks[ownerID+":"+m.Slug]
		if q.Status == "bookmarked" && !bm {
			continue
		}
		out = append(out, m.ProjectSummary(nil, &domain.UserQuestionProgress{Status: "not_started", Bookmarked: bm}))
	}
	return application.CatalogListResult{
		Questions: out,
		Upcoming:  []domain.UpcomingQuestionSummary{},
		Page:      domain.PageInfo{Total: len(out)},
	}, nil
}
func (s *memStore) GetCatalogQuestion(_ context.Context, ownerID, slug string, version int) (domain.PublicQuestion, error) {
	if version <= 0 {
		m, ok := s.cat.GetLatestPublished(slug)
		if !ok {
			return domain.PublicQuestion{}, domain.ErrNotFound()
		}
		return m.ProjectPublic(), nil
	}
	m, ok := s.cat.GetVersion(slug, version)
	if !ok {
		return domain.PublicQuestion{}, domain.ErrNotFound()
	}
	if m.EffectiveLifecycleStatus() == domain.LifecyclePublished {
		return m.ProjectPublic(), nil
	}
	for _, a := range s.attempts {
		if a.OwnerID == ownerID && a.QuestionSlug == slug && a.QuestionVersion == version {
			return m.ProjectPublic(), nil
		}
	}
	return domain.PublicQuestion{}, domain.ErrNotFound()
}
func (s *memStore) SetQuestionBookmark(_ context.Context, ownerID, slug string, bookmarked bool, _ time.Time) (domain.UserQuestionProgress, error) {
	if _, ok := s.cat.GetLatestPublished(slug); !ok {
		return domain.UserQuestionProgress{}, domain.ErrNotFound()
	}
	s.bookmarks[ownerID+":"+slug] = bookmarked
	return domain.UserQuestionProgress{Status: "not_started", Bookmarked: bookmarked}, nil
}
func (s *memStore) GetUserProgressSummary(context.Context, string) (domain.UserProgressSummary, error) {
	return domain.UserProgressSummary{LiveCount: len(s.cat.ListPublished(content.QuestionQuery{}))}, nil
}
func (s *memStore) GetUserProgressDashboard(context.Context, string, time.Time) (domain.UserProgressDashboard, error) {
	return domain.UserProgressDashboard{Summary: domain.UserProgressSummary{LiveCount: len(s.cat.ListPublished(content.QuestionQuery{}))}}, nil
}
func (s *memStore) IsNonAnonymousAccount(_ context.Context, userID string) (bool, error) {
	return userID != "anon-user", nil
}
func (s *memStore) SweepExpiredLeases(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}

func (s *memStore) HasActivePlus(context.Context, string) (bool, error) { return true, nil }
func (s *memStore) PurgeExpired(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}
func (s *memStore) CreateAttempt(_ context.Context, p application.CreateAttemptParams) (domain.Attempt, domain.Board, error) {
	id := uuid.NewString()
	level := p.CandidateLevel
	if level == "" {
		level = domain.LevelMid
	}
	a := domain.Attempt{
		ID: id, OwnerID: p.OwnerID, ClientStartID: p.ClientStartID, Mode: p.Mode, CandidateLevel: level,
		QuestionSlug: p.QuestionSlug, QuestionVersion: p.QuestionVersion, PolicyVersion: p.PolicyVersion, RubricVersion: p.RubricVersion,
		Status: domain.StatusActive, Stage: domain.StageBriefClarify, Revision: 1,
		ConstraintID: p.ConstraintID, ShownHints: map[domain.Stage][]domain.HintSpec{}, ReportStatus: domain.ReportNone,
		CreatedAt: p.Now, UpdatedAt: p.Now, ExpiresAt: p.Now.Add(domain.IncompleteAttemptTTL),
	}
	b := domain.Board{AttemptID: id, SchemaVersion: 1, BoardRevision: 0, Scene: domain.EmptyBoardSceneJSON(), UpdatedAt: p.Now}
	s.attempts[id] = a
	s.boards[id] = b
	return a, b, nil
}
func (s *memStore) ListAttempts(_ context.Context, ownerID string, _ int) ([]domain.AttemptSummary, error) {
	var out []domain.AttemptSummary
	for _, a := range s.attempts {
		if a.OwnerID == ownerID {
			out = append(out, domain.AttemptSummary{ID: a.ID, QuestionSlug: a.QuestionSlug, QuestionVer: a.QuestionVersion, Mode: a.Mode, CandidateLevel: a.CandidateLevel, Status: a.Status, Stage: a.Stage, ReportStatus: a.ReportStatus})
		}
	}
	return out, nil
}
func (s *memStore) GetLatestAttemptByQuestion(_ context.Context, ownerID string) (map[string]domain.AttemptSummary, error) {
	out := map[string]domain.AttemptSummary{}
	for _, a := range s.attempts {
		if a.OwnerID == ownerID {
			out[a.QuestionSlug] = domain.AttemptSummary{ID: a.ID, QuestionSlug: a.QuestionSlug, Status: a.Status}
		}
	}
	return out, nil
}
func (s *memStore) GetAttempt(_ context.Context, ownerID, id string) (domain.Attempt, error) {
	a, ok := s.attempts[id]
	if !ok || a.OwnerID != ownerID {
		return domain.Attempt{}, domain.ErrNotFound()
	}
	return a, nil
}
func (s *memStore) GetRoomData(_ context.Context, ownerID, id string) (domain.Attempt, domain.Board, []domain.Checkpoint, []domain.Turn, *domain.DebriefReport, error) {
	a, err := s.GetAttempt(context.Background(), ownerID, id)
	if err != nil {
		return domain.Attempt{}, domain.Board{}, nil, nil, nil, err
	}
	var rep *domain.DebriefReport
	if r, ok := s.reports[id]; ok {
		rep = &r
	}
	return a, s.boards[id], s.checkpoints[id], s.turns[id], rep, nil
}
func (s *memStore) GetTurnByRequestID(_ context.Context, ownerID, id, reqID string) (domain.Turn, domain.Attempt, *domain.DebriefReport, error) {
	a, err := s.GetAttempt(context.Background(), ownerID, id)
	if err != nil {
		return domain.Turn{}, domain.Attempt{}, nil, err
	}
	for _, t := range s.turns[id] {
		if t.RequestID == reqID {
			var rep *domain.DebriefReport
			if r, ok := s.reports[id]; ok {
				rep = &r
			}
			return t, a, rep, nil
		}
	}
	return domain.Turn{}, domain.Attempt{}, nil, domain.ErrNotFound()
}
func (s *memStore) GetReport(_ context.Context, ownerID, id string) (domain.Attempt, *domain.DebriefReport, error) {
	a, err := s.GetAttempt(context.Background(), ownerID, id)
	if err != nil {
		return domain.Attempt{}, nil, err
	}
	if r, ok := s.reports[id]; ok {
		return a, &r, nil
	}
	return a, nil, nil
}
func (s *memStore) SaveBoard(_ context.Context, p application.SaveBoardParams) (domain.Board, int64, error) {
	a, err := s.GetAttempt(context.Background(), p.OwnerID, p.AttemptID)
	if err != nil {
		return domain.Board{}, 0, err
	}
	b := s.boards[p.AttemptID]
	if b.BoardRevision != p.BaseBoardRevision {
		return domain.Board{}, 0, domain.ErrBoardConflict(b.BoardRevision)
	}
	b.BoardRevision++
	b.Scene = p.Scene
	b.ElementCount = p.ElementCount
	s.boards[p.AttemptID] = b
	a.BoardRevision = b.BoardRevision
	s.attempts[p.AttemptID] = a
	return b, a.Revision, nil
}
func (s *memStore) ApplyAction(_ context.Context, p application.ApplyActionParams) (domain.Attempt, *domain.Checkpoint, error) {
	a, err := s.GetAttempt(context.Background(), p.OwnerID, p.AttemptID)
	if err != nil {
		return domain.Attempt{}, nil, err
	}
	if err := domain.ValidateAction(a, p.Action); err != nil {
		return domain.Attempt{}, nil, err
	}
	switch p.Action {
	case domain.ActionPause:
		a.Paused = true
	case domain.ActionResume:
		a.Paused = false
	case domain.ActionShowHint:
		if len(p.StageHints) > 0 {
			cur := len(a.ShownHints[p.HintStage])
			if cur < len(p.StageHints) {
				a.ShownHints[p.HintStage] = append(a.ShownHints[p.HintStage], p.StageHints[cur])
			}
		}
	case domain.ActionAdvanceStage:
		if ns, ok := domain.NextStage(a.Stage); ok {
			a.Stage = ns
		}
	case domain.ActionFinish:
		a.Status = domain.StatusFinalizing
		a.ReportStatus = domain.ReportPending
	}
	a.Revision++
	s.attempts[a.ID] = a
	return a, nil, nil
}
func (s *memStore) ClaimTurn(_ context.Context, p application.ClaimTurnParams) (application.ClaimTurnResult, error) {
	a, err := s.GetAttempt(context.Background(), p.OwnerID, p.AttemptID)
	if err != nil {
		return application.ClaimTurnResult{}, err
	}
	t := domain.Turn{ID: uuid.NewString(), AttemptID: a.ID, RequestID: p.RequestID, TurnType: p.TurnType, InputText: p.InputText, Status: domain.TurnStatusPending}
	return application.ClaimTurnResult{
		Outcome: application.ClaimGranted, LeaseExpiresAt: time.Now().Add(domain.PendingTurnLeaseTTL), Attempt: a, Board: s.boards[a.ID],
		Checkpoints: s.checkpoints[a.ID], Turns: s.turns[a.ID], Turn: t,
	}, nil
}
func (s *memStore) CommitTurn(_ context.Context, p application.CommitTurnParams) (application.CommitTurnResult, error) {
	a := s.attempts[p.AttemptID]
	if p.AdvanceToStage != "" {
		a.Stage = p.AdvanceToStage
		a.CompletedStages = domain.AddCompletedStage(a.CompletedStages, p.CheckpointStage)
	}
	if p.StageCoverage != nil {
		a.StageCoverage = p.StageCoverage
	}
	a.Revision++
	a.LatestTurnSeq++
	t := domain.Turn{ID: uuid.NewString(), AttemptID: a.ID, RequestID: p.RequestID, Stage: p.CheckpointStage, TurnSeq: &a.LatestTurnSeq, Status: domain.TurnStatusCompleted, Output: &p.Output}
	s.turns[a.ID] = append(s.turns[a.ID], t)
	var cp *domain.Checkpoint
	if p.CreateCheckpoint {
		c := domain.Checkpoint{ID: uuid.NewString(), AttemptID: a.ID, Stage: p.CheckpointStage, StageRevision: 1, SummaryText: p.CheckpointSummary}
		s.checkpoints[a.ID] = append(s.checkpoints[a.ID], c)
		cp = &c
	}
	s.attempts[a.ID] = a
	return application.CommitTurnResult{Attempt: a, Turn: t, Checkpoint: cp, Credits: aiDomain.CreditState{Remaining: 9, Limit: 10}}, nil
}
func (s *memStore) CommitDebrief(_ context.Context, p application.CommitDebriefParams) (application.CommitDebriefResult, error) {
	a := s.attempts[p.AttemptID]
	a.Status = domain.StatusCompleted
	a.ReportStatus = domain.ReportReady
	a.Revision++
	s.attempts[a.ID] = a
	s.reports[a.ID] = p.Report
	t := domain.Turn{ID: uuid.NewString(), AttemptID: a.ID, RequestID: p.RequestID, Status: domain.TurnStatusCompleted, Output: &p.Output}
	s.turns[a.ID] = append(s.turns[a.ID], t)
	return application.CommitDebriefResult{Attempt: a, Turn: t, Report: p.Report, Credits: aiDomain.CreditState{Remaining: 8, Limit: 10}}, nil
}
func (s *memStore) FailTurn(context.Context, string, string, string, string, string, bool, time.Time) error {
	return nil
}
func (s *memStore) RevealConstraint(context.Context, string, string, string, time.Time) (bool, error) {
	return true, nil
}
func (s *memStore) DeleteAttempt(_ context.Context, ownerID, id string) error {
	if _, err := s.GetAttempt(context.Background(), ownerID, id); err != nil {
		return err
	}
	delete(s.attempts, id)
	return nil
}

func makeRouter(enabled bool) (http.Handler, *memStore) {
	cat, err := content.LoadEmbedded()
	if err != nil {
		panic(err)
	}
	store := newMemStore()
	svc := application.NewService(enabled, config.AIConfig{RequestDeadline: 15 * time.Second}, 10, cat, store, &memGen{reply: "Good point."}, memLimiter{})
	h := NewHandler(svc)
	r := chi.NewRouter()
	h.RegisterRoutes(r, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			uid := req.Header.Get("X-User")
			if uid == "" {
				uid = "owner-1"
			}
			ctx := context.WithValue(req.Context(), auth.ContextKeyUserID, uid)
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	})
	return r, store
}

func doJSON(r http.Handler, method, path, user string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User", user)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestInterviewHTTPVerticalSliceEndToEnd(t *testing.T) {
	r, _ := makeRouter(true)

	// Browse questions & detail.
	if w := doJSON(r, "GET", "/interview/questions?search=webhook&maxMinutes=60", "owner-1", nil); w.Code != http.StatusOK {
		t.Fatalf("list questions = %d body=%s", w.Code, w.Body.String())
	}
	if w := doJSON(r, "GET", "/interview/questions/webhook-delivery?version=1", "owner-1", nil); w.Code != http.StatusOK {
		t.Fatalf("get question = %d", w.Code)
	}

	// Create attempt with explicit candidateLevel, verify default mid, and reject invalid level.
	if w := doJSON(r, "POST", "/interview/attempts", "owner-1", map[string]any{
		"questionSlug": "webhook-delivery", "clientStartId": uuid.NewString(), "mode": "guided", "candidateLevel": "staff",
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid candidateLevel = %d want 400 body=%s", w.Code, w.Body.String())
	}
	w := doJSON(r, "POST", "/interview/attempts", "owner-1", map[string]any{
		"questionSlug": "webhook-delivery", "clientStartId": uuid.NewString(), "mode": "guided", "candidateLevel": "senior",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create attempt = %d body=%s", w.Code, w.Body.String())
	}
	var created struct {
		Data domain.RoomState `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if created.Data.Attempt.CandidateLevel != domain.LevelSenior {
		t.Fatalf("expected senior candidateLevel, got %q", created.Data.Attempt.CandidateLevel)
	}
	id := created.Data.Attempt.ID

	// Owner-scoped isolation check across every attempt child route.
	if w := doJSON(r, "GET", "/interview/attempts/"+id, "other-2", nil); w.Code != http.StatusNotFound {
		t.Fatalf("other user read = %d want 404", w.Code)
	}
	if w := doJSON(r, "PUT", "/interview/attempts/"+id+"/board", "other-2", map[string]any{
		"baseBoardRevision": 0,
		"scene":             json.RawMessage(`{"version":1,"elements":[],"notes":[]}`),
	}); w.Code != http.StatusNotFound {
		t.Fatalf("other user board save = %d want 404", w.Code)
	}
	if w := doJSON(r, "POST", "/interview/attempts/"+id+"/actions", "other-2", map[string]any{"action": "pause", "expectedRevision": 1}); w.Code != http.StatusNotFound {
		t.Fatalf("other user action = %d want 404", w.Code)
	}
	if w := doJSON(r, "POST", "/interview/attempts/"+id+"/turns/stream", "other-2", map[string]any{
		"requestId": uuid.NewString(), "turnType": "clarification", "attemptRevision": 1, "boardRevision": 0, "text": "Steal?",
	}); w.Code != http.StatusNotFound {
		t.Fatalf("other user turn stream = %d want 404", w.Code)
	}
	if w := doJSON(r, "GET", "/interview/attempts/"+id+"/report", "other-2", nil); w.Code != http.StatusNotFound {
		t.Fatalf("other user report = %d want 404", w.Code)
	}
	if w := doJSON(r, "DELETE", "/interview/attempts/"+id, "other-2", nil); w.Code != http.StatusNotFound {
		t.Fatalf("other user delete = %d want 404", w.Code)
	}

	// List attempts & read room.
	if w := doJSON(r, "GET", "/interview/attempts?limit=10", "owner-1", nil); w.Code != http.StatusOK {
		t.Fatalf("list attempts = %d", w.Code)
	}
	if w := doJSON(r, "GET", "/interview/attempts/"+id, "owner-1", nil); w.Code != http.StatusOK {
		t.Fatalf("get attempt = %d", w.Code)
	}

	// Save board.
	w = doJSON(r, "PUT", "/interview/attempts/"+id+"/board", "owner-1", map[string]any{
		"baseBoardRevision": 0,
		"scene":             json.RawMessage(`{"version":1,"elements":[{"id":"el-1","type":"rectangle","text":"Order API"}],"notes":[]}`),
	})
	if w.Code != http.StatusOK {
		t.Fatalf("save board = %d body=%s", w.Code, w.Body.String())
	}

	// Actions: show hint, pause, resume.
	w = doJSON(r, "POST", "/interview/attempts/"+id+"/actions", "owner-1", map[string]any{"action": "show_hint", "expectedRevision": 1})
	if w.Code != http.StatusOK {
		t.Fatalf("show_hint = %d body=%s", w.Code, w.Body.String())
	}

	// Stream interactive checkpoint turn (exercises 2-round tool calling + SSE).
	turnReqID := uuid.NewString()
	w = doJSON(r, "POST", "/interview/attempts/"+id+"/turns/stream", "owner-1", map[string]any{
		"requestId": turnReqID, "turnType": "checkpoint", "attemptRevision": 2, "boardRevision": 1, "text": "Walkthrough",
	})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "turn.completed") {
		t.Fatalf("stream checkpoint = %d body=%s", w.Code, w.Body.String())
	}

	// Readback turn by requestId (owner succeeds, other user gets 404).
	if w := doJSON(r, "GET", "/interview/attempts/"+id+"/turns/"+turnReqID, "owner-1", nil); w.Code != http.StatusOK {
		t.Fatalf("get turn = %d", w.Code)
	}
	if w := doJSON(r, "GET", "/interview/attempts/"+id+"/turns/"+turnReqID, "other-2", nil); w.Code != http.StatusNotFound {
		t.Fatalf("other user get turn = %d want 404", w.Code)
	}

	// Finish and generate debrief.
	if w := doJSON(r, "POST", "/interview/attempts/"+id+"/actions", "owner-1", map[string]any{"action": "finish", "expectedRevision": 3}); w.Code != http.StatusOK {
		t.Fatalf("finish = %d body=%s", w.Code, w.Body.String())
	}
	w = doJSON(r, "POST", "/interview/attempts/"+id+"/turns/stream", "owner-1", map[string]any{
		"requestId": uuid.NewString(), "turnType": "debrief", "attemptRevision": 4, "boardRevision": 1, "text": "Report",
	})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "turn.completed") {
		t.Fatalf("stream debrief = %d body=%s", w.Code, w.Body.String())
	}
	if w := doJSON(r, "GET", "/interview/attempts/"+id+"/report", "owner-1", nil); w.Code != http.StatusOK {
		t.Fatalf("get report = %d", w.Code)
	}

	// Delete attempt.
	if w := doJSON(r, "DELETE", "/interview/attempts/"+id, "owner-1", nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete attempt = %d", w.Code)
	}

	// Disabled feature returns 503 on create and new turns while keeping owner read/board/delete available.
	disabled, disabledStore := makeRouter(false)
	if w := doJSON(disabled, "POST", "/interview/attempts", "owner-1", map[string]any{
		"questionSlug": "webhook-delivery", "clientStartId": uuid.NewString(), "mode": "guided",
	}); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled create = %d want 503", w.Code)
	}
	existing, _, _ := disabledStore.CreateAttempt(context.Background(), application.CreateAttemptParams{
		OwnerID: "owner-1", ClientStartID: uuid.NewString(), Mode: domain.ModeGuided,
		QuestionSlug: "webhook-delivery", QuestionVersion: 1, PolicyVersion: 1, RubricVersion: 1,
		ConstraintID: "slow_merchant_destination", Now: time.Now().UTC(),
	})
	if w := doJSON(disabled, "GET", "/interview/attempts/"+existing.ID, "owner-1", nil); w.Code != http.StatusOK {
		t.Fatalf("disabled read = %d want 200", w.Code)
	}
	if w := doJSON(disabled, "PUT", "/interview/attempts/"+existing.ID+"/board", "owner-1", map[string]any{
		"baseBoardRevision": 0, "scene": json.RawMessage(`{"version":1,"elements":[],"notes":[]}`),
	}); w.Code != http.StatusOK {
		t.Fatalf("disabled board save = %d want 200", w.Code)
	}
	if w := doJSON(disabled, "POST", "/interview/attempts/"+existing.ID+"/turns/stream", "owner-1", map[string]any{
		"requestId": uuid.NewString(), "turnType": "clarification", "attemptRevision": 1, "boardRevision": 1, "text": "Blocked?",
	}); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled turn stream = %d want 503", w.Code)
	}
	if w := doJSON(disabled, "DELETE", "/interview/attempts/"+existing.ID, "owner-1", nil); w.Code != http.StatusNoContent {
		t.Fatalf("disabled delete = %d want 204", w.Code)
	}
}

func TestInterviewCatalogProgressBookmarkAndValidation(t *testing.T) {
	r, _ := makeRouter(true)

	w := doJSON(r, "GET", "/interview/catalog", "owner-1", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"stageFlow"`) || !strings.Contains(w.Body.String(), `"levels"`) || !strings.Contains(w.Body.String(), `"hintsFree":true`) {
		t.Fatalf("GET /interview/catalog failed: %d body=%s", w.Code, w.Body.String())
	}
	if w := doJSON(r, "GET", "/interview/progress", "owner-1", nil); w.Code != http.StatusOK {
		t.Fatalf("GET /interview/progress failed: %d body=%s", w.Code, w.Body.String())
	}
	if w := doJSON(r, "PUT", "/interview/questions/url-shortener/bookmark", "owner-1", map[string]any{"bookmarked": true}); w.Code != http.StatusOK {
		t.Fatalf("PUT bookmark failed: %d body=%s", w.Code, w.Body.String())
	}
	if w := doJSON(r, "PUT", "/interview/questions/url-shortener/bookmark", "anon-user", map[string]any{"bookmarked": true}); w.Code != http.StatusForbidden {
		t.Fatalf("anon bookmark = %d want 403", w.Code)
	}

	// Strict query param validation -> 400.
	for _, bad := range []string{
		"/interview/questions?difficulty=impossible",
		"/interview/questions?topic=unknown",
		"/interview/questions?status=bogus",
		"/interview/questions?sort=random",
		"/interview/questions?maxMinutes=5",
		"/interview/questions?limit=999",
		"/interview/questions/webhook-delivery?version=abc",
		"/interview/questions?search=" + strings.Repeat("a", 101),
		"/interview/attempts?limit=abc",
		"/interview/attempts?limit=0",
		"/interview/attempts?limit=99",
	} {
		if w := doJSON(r, "GET", bad, "owner-1", nil); w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d body=%s", bad, w.Code, w.Body.String())
		}
	}

	// Rate limit check on POST /interview/attempts/{id}/turns/stream (30/min).
	for i := 0; i < 30; i++ {
		_ = doJSON(r, "POST", "/interview/attempts/nonexistent/turns/stream", "stream-burst-user", map[string]any{
			"requestId": uuid.NewString(), "turnType": "clarification", "attemptRevision": 1, "boardRevision": 0, "text": "Ping",
		})
	}
	if w := doJSON(r, "POST", "/interview/attempts/nonexistent/turns/stream", "stream-burst-user", map[string]any{
		"requestId": uuid.NewString(), "turnType": "clarification", "attemptRevision": 1, "boardRevision": 0, "text": "Ping",
	}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 31st streamTurn, got %d", w.Code)
	}

	// Rate limit check on POST /interview/attempts (10/min).
	for i := 0; i < 10; i++ {
		_ = doJSON(r, "POST", "/interview/attempts", "burst-user", map[string]any{
			"questionSlug": "webhook-delivery", "clientStartId": uuid.NewString(), "mode": "guided",
		})
	}
	if w := doJSON(r, "POST", "/interview/attempts", "burst-user", map[string]any{
		"questionSlug": "webhook-delivery", "clientStartId": uuid.NewString(), "mode": "guided",
	}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 11th createAttempt, got %d", w.Code)
	}
}
