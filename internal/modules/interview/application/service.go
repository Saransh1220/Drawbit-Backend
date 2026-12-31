package application

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	aiDomain "github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/modules/interview/content"
	"github.com/drawbit/backend/internal/modules/interview/domain"
	"github.com/drawbit/backend/internal/shared/config"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
)

type Service struct {
	enabled        bool
	aiCfg          config.AIConfig
	monthlyCredits int
	catalog        *content.Catalog
	policies       *content.PolicyBundle
	store          Store
	generator      ToolStreamGenerator
	limiter        Limiter
	logger         *slog.Logger
	now            func() time.Time
}

type Option func(*Service)

func WithClock(clock func() time.Time) Option {
	return func(s *Service) {
		if clock != nil {
			s.now = clock
		}
	}
}

func WithLogger(logger *slog.Logger) Option {
	return func(s *Service) {
		if logger != nil {
			s.logger = logger
		}
	}
}

func WithPolicies(bundle *content.PolicyBundle) Option {
	return func(s *Service) {
		if bundle != nil {
			s.policies = bundle
		}
	}
}

func NewService(
	enabled bool,
	aiCfg config.AIConfig,
	monthlyCredits int,
	catalog *content.Catalog,
	store Store,
	generator ToolStreamGenerator,
	limiter Limiter,
	opts ...Option,
) *Service {
	s := &Service{
		enabled:        enabled,
		aiCfg:          aiCfg,
		monthlyCredits: monthlyCredits,
		catalog:        catalog,
		store:          store,
		generator:      generator,
		limiter:        limiter,
		logger:         slog.Default(),
		now:            func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		opt(s)
	}
	if len(s.catalog.All()) > 0 && s.policies == nil {
		if bundle, err := content.LoadPolicies(s.catalog); err == nil {
			s.policies = bundle
		}
	}
	return s
}

func (s *Service) loadLevelPolicies(ctx context.Context) []domain.LevelPolicy {
	if s.store != nil {
		if list, err := s.store.ListLevelPolicies(ctx); err == nil && len(list) > 0 {
			return list
		}
	}
	if s.policies != nil {
		return s.policies.Levels
	}
	return nil
}

func (s *Service) levelPolicyFor(ctx context.Context, level domain.CandidateLevel) domain.LevelPolicy {
	eff := effectiveCandidateLevel(level)
	for _, lp := range s.loadLevelPolicies(ctx) {
		if lp.Level == eff {
			return lp
		}
	}
	if s.policies != nil {
		return s.policies.PolicyFor(eff)
	}
	return domain.LevelPolicy{Level: eff}
}

func (s *Service) stageCriteriaFor(ctx context.Context, slug string) map[domain.Stage][]domain.StageCriterion {
	if s.store != nil {
		if m, err := s.store.ListStageCriteria(ctx, slug); err == nil && len(m) > 0 {
			return m
		}
	}
	if s.policies != nil {
		return s.policies.StageCriteria[slug]
	}
	return nil
}

func (s *Service) buildRoomState(
	ctx context.Context,
	q domain.QuestionManifest,
	attempt domain.Attempt,
	board domain.Board,
	cps []domain.Checkpoint,
	turns []domain.Turn,
	report *domain.DebriefReport,
	now time.Time,
) domain.RoomState {
	content.PopulateAttemptViews(&attempt, q, now)
	lp := s.levelPolicyFor(ctx, attempt.CandidateLevel)
	allCriteria := s.stageCriteriaFor(ctx, q.Slug)
	stageCriteriaView := projectStageCriteria(allCriteria, attempt.CandidateLevel, attempt.StageCoverage)
	clarUsed, cpUsed := countUsageByStage(turns, cps)
	return domain.RoomState{
		Attempt:            attempt,
		Question:           q.ProjectPublic(),
		Board:              board,
		Checkpoints:        cps,
		Turns:              turns,
		Report:             report,
		LevelPolicy:        &lp,
		StageCriteria:      stageCriteriaView,
		ClarificationsUsed: clarUsed,
		CheckpointsUsed:    cpUsed,
		AIEnabled:          s.Enabled(),
		ServerNow:          now,
	}
}

func projectStageCriteria(
	all map[domain.Stage][]domain.StageCriterion,
	level domain.CandidateLevel,
	coverage domain.StageCoverage,
) map[domain.Stage][]domain.StageCriterionState {
	out := make(map[domain.Stage][]domain.StageCriterionState, len(domain.StageOrder))
	for _, st := range domain.StageOrder {
		filtered := domain.FilterCriteriaForLevel(all[st], effectiveCandidateLevel(level))
		states := make([]domain.StageCriterionState, 0, len(filtered))
		cov := coverage[st]
		for _, it := range filtered {
			status := domain.CriterionMissing
			if cov != nil && cov[it.ID] == domain.CriterionCovered {
				status = domain.CriterionCovered
			}
			states = append(states, domain.StageCriterionState{
				ID:       it.ID,
				Text:     it.Text,
				MinLevel: it.MinLevel,
				Status:   status,
			})
		}
		out[st] = states
	}
	return out
}

func countUsageByStage(turns []domain.Turn, cps []domain.Checkpoint) (map[domain.Stage]int, map[domain.Stage]int) {
	clar := make(map[domain.Stage]int, len(domain.StageOrder))
	cpCount := make(map[domain.Stage]int, len(domain.StageOrder))
	for _, t := range turns {
		if t.TurnType == domain.TurnClarification && t.Status == domain.TurnStatusCompleted && t.Stage != "" {
			clar[t.Stage]++
		}
	}
	for _, cp := range cps {
		if !cp.Skipped {
			cpCount[cp.Stage]++
		}
	}
	return clar, cpCount
}

func (s *Service) Enabled() bool {
	return s != nil && s.enabled && s.generator != nil && s.store != nil && s.limiter != nil
}

func (s *Service) GetCatalog(ctx context.Context, ownerID string) (domain.CatalogResponse, error) {
	summary := domain.UserProgressSummary{
		LiveCount: len(s.catalog.ListPublished(content.QuestionQuery{})),
	}
	if ownerID != "" && s.store != nil {
		dbSum, err := s.store.GetUserProgressSummary(ctx, ownerID)
		if err != nil {
			return domain.CatalogResponse{}, err
		}
		summary = dbSum
	}
	levelPolicies := s.loadLevelPolicies(ctx)
	levelOptions := make([]domain.CandidateLevelOption, 0, len(levelPolicies))
	for _, lp := range levelPolicies {
		levelOptions = append(levelOptions, lp.ToOption())
	}
	return domain.CatalogResponse{
		InterviewEnabled: s.Enabled(),
		ModesAvailable:   []domain.Mode{domain.ModeGuided},
		Levels:           levelOptions,
		Topics:           content.Topics(),
		Difficulties:     content.Difficulties(),
		DurationOptions:  content.DurationOptions(),
		StageFlow:        content.StageFlow(),
		Policy: domain.PolicyInfo{
			IncompleteRetentionDays: int(domain.IncompleteAttemptTTL / (24 * time.Hour)),
			CompletedRetentionDays:  int(domain.CompletedAttemptTTL / (24 * time.Hour)),
			CreditsPerTurn:          1,
			MaxActiveAttempts:       domain.MaxActiveAttemptsPerAccount,
			HintsFree:               true,
			AwayWarningHours:        domain.DefaultMaxActiveSegmentSecs / 3600,
		},
		UserProgressSummary: summary,
		ServerNow:           s.now(),
	}, nil
}

func (s *Service) GetProgress(ctx context.Context, ownerID string) (domain.UserProgressDashboard, error) {
	if s.store == nil {
		return domain.UserProgressDashboard{}, domain.ErrDisabled()
	}
	return s.store.GetUserProgressDashboard(ctx, ownerID, s.now())
}

func (s *Service) SetBookmark(ctx context.Context, ownerID, slug string, bookmarked bool) (domain.UserQuestionProgress, error) {
	if s.store == nil {
		return domain.UserQuestionProgress{}, domain.ErrDisabled()
	}
	if err := s.requireNonAnonymous(ctx, ownerID); err != nil {
		return domain.UserQuestionProgress{}, err
	}
	return s.store.SetQuestionBookmark(ctx, ownerID, strings.TrimSpace(slug), bookmarked, s.now())
}

func (s *Service) ListQuestions(ctx context.Context, ownerID string, query CatalogQuery) (CatalogListResult, error) {
	return s.store.ListCatalogQuestions(ctx, ownerID, query, s.now())
}

func (s *Service) GetQuestion(ctx context.Context, ownerID, slug string, version int) (domain.PublicQuestion, error) {
	return s.store.GetCatalogQuestion(ctx, ownerID, strings.TrimSpace(slug), version)
}

func (s *Service) requireNonAnonymous(ctx context.Context, ownerID string) error {
	if s.store == nil {
		return domain.ErrDisabled()
	}
	ok, err := s.store.IsNonAnonymousAccount(ctx, ownerID)
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrAccountRequired()
	}
	return nil
}

func (s *Service) CreateAttempt(ctx context.Context, ownerID, slug, clientStartID string, mode domain.Mode, level domain.CandidateLevel) (domain.RoomState, error) {
	if !s.Enabled() {
		return domain.RoomState{}, domain.ErrDisabled()
	}
	if mode == "" {
		mode = domain.ModeGuided
	}
	if mode != domain.ModeGuided {
		return domain.RoomState{}, domain.ErrInvalidRequest("Only guided mode is currently available.")
	}
	if level == "" {
		level = domain.LevelMid
	}
	if !domain.IsValidCandidateLevel(level) {
		return domain.RoomState{}, domain.ErrInvalidRequest("candidateLevel must be junior, mid, or senior.")
	}
	if _, err := uuid.Parse(strings.TrimSpace(clientStartID)); err != nil {
		return domain.RoomState{}, domain.ErrInvalidRequest("clientStartId must be a valid UUID.")
	}
	if err := s.requireNonAnonymous(ctx, ownerID); err != nil {
		return domain.RoomState{}, err
	}
	q, ok := s.catalog.GetLatestPublished(strings.TrimSpace(slug))
	if !ok {
		return domain.RoomState{}, domain.ErrNotFound()
	}
	hasPlus, err := s.store.HasActivePlus(ctx, ownerID)
	if err != nil {
		return domain.RoomState{}, err
	}
	if !hasPlus {
		return domain.RoomState{}, aiDomain.ErrPlusRequired()
	}
	now := s.now()
	constraintID := q.Constraints[0].ID
	attempt, board, err := s.store.CreateAttempt(ctx, CreateAttemptParams{
		OwnerID:         ownerID,
		ClientStartID:   strings.ToLower(strings.TrimSpace(clientStartID)),
		Mode:            mode,
		CandidateLevel:  level,
		QuestionSlug:    q.Slug,
		QuestionVersion: q.Version,
		PolicyVersion:   q.PolicyVersion,
		RubricVersion:   q.RubricVersion,
		ConstraintID:    constraintID,
		Now:             now,
	})
	if err != nil {
		return domain.RoomState{}, err
	}
	return s.buildRoomState(ctx, q, attempt, board, []domain.Checkpoint{}, []domain.Turn{}, nil, now), nil
}

func (s *Service) ListAttempts(ctx context.Context, ownerID string, limit int) ([]domain.AttemptSummary, error) {
	items, err := s.store.ListAttempts(ctx, ownerID, limit)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if q, ok := s.catalog.GetVersion(items[i].QuestionSlug, items[i].QuestionVer); ok {
			items[i].QuestionTitle = q.Title
		}
	}
	return items, nil
}

func (s *Service) GetRoomState(ctx context.Context, ownerID, attemptID string) (domain.RoomState, error) {
	if _, err := uuid.Parse(attemptID); err != nil {
		return domain.RoomState{}, domain.ErrNotFound()
	}
	attempt, board, cps, turns, report, err := s.store.GetRoomData(ctx, ownerID, attemptID)
	if err != nil {
		return domain.RoomState{}, err
	}
	q, ok := s.catalog.GetVersion(attempt.QuestionSlug, attempt.QuestionVersion)
	if !ok {
		return domain.RoomState{}, domain.ErrNotFound()
	}
	now := s.now()
	return s.buildRoomState(ctx, q, attempt, board, cps, turns, report, now), nil
}

func (s *Service) SaveBoard(ctx context.Context, ownerID, attemptID string, baseBoardRevision int64, rawScene json.RawMessage) (domain.Board, int64, error) {
	if _, err := uuid.Parse(attemptID); err != nil {
		return domain.Board{}, 0, domain.ErrNotFound()
	}
	if baseBoardRevision < 0 {
		return domain.Board{}, 0, domain.ErrInvalidRequest("baseBoardRevision must be non-negative.")
	}
	if err := s.requireNonAnonymous(ctx, ownerID); err != nil {
		return domain.Board{}, 0, err
	}
	compact, elemCount, _, err := domain.ValidateBoardScene(rawScene)
	if err != nil {
		return domain.Board{}, 0, err
	}
	return s.store.SaveBoard(ctx, SaveBoardParams{
		OwnerID:           ownerID,
		AttemptID:         attemptID,
		BaseBoardRevision: baseBoardRevision,
		Scene:             compact,
		ElementCount:      elemCount,
		Now:               s.now(),
	})
}

func (s *Service) ApplyAction(ctx context.Context, ownerID, attemptID string, req domain.ActionRequest) (domain.Attempt, *domain.Checkpoint, error) {
	if _, err := uuid.Parse(attemptID); err != nil {
		return domain.Attempt{}, nil, domain.ErrNotFound()
	}
	if err := s.requireNonAnonymous(ctx, ownerID); err != nil {
		return domain.Attempt{}, nil, err
	}
	attempt, err := s.store.GetAttempt(ctx, ownerID, attemptID)
	if err != nil {
		return domain.Attempt{}, nil, err
	}
	q, ok := s.catalog.GetVersion(attempt.QuestionSlug, attempt.QuestionVersion)
	if !ok {
		return domain.Attempt{}, nil, domain.ErrNotFound()
	}
	now := s.now()
	params := ApplyActionParams{
		OwnerID:           ownerID,
		AttemptID:         attemptID,
		Action:            req.Action,
		ExpectedRevision:  req.ExpectedRevision,
		ExpectedHintCount: req.ExpectedHintCount,
		TargetStage:       req.Stage,
		Now:               now,
	}
	if req.Action == domain.ActionShowHint {
		params.StageHints = q.Hints[attempt.Stage]
		params.HintStage = attempt.Stage
	}
	updated, cp, err := s.store.ApplyAction(ctx, params)
	if err != nil {
		return domain.Attempt{}, nil, err
	}
	content.PopulateAttemptViews(&updated, q, now)
	return updated, cp, nil
}

func (s *Service) GetTurnByRequestID(ctx context.Context, ownerID, attemptID, requestID string) (domain.Turn, domain.Attempt, *domain.DebriefReport, error) {
	if _, err := uuid.Parse(attemptID); err != nil {
		return domain.Turn{}, domain.Attempt{}, nil, domain.ErrNotFound()
	}
	if _, err := uuid.Parse(requestID); err != nil {
		return domain.Turn{}, domain.Attempt{}, nil, domain.ErrNotFound()
	}
	turn, attempt, report, err := s.store.GetTurnByRequestID(ctx, ownerID, attemptID, requestID)
	if err != nil {
		return domain.Turn{}, domain.Attempt{}, nil, err
	}
	if q, ok := s.catalog.GetVersion(attempt.QuestionSlug, attempt.QuestionVersion); ok {
		content.PopulateAttemptViews(&attempt, q, s.now())
	}
	return turn, attempt, report, nil
}

func (s *Service) GetReport(ctx context.Context, ownerID, attemptID string) (domain.Attempt, *domain.DebriefReport, error) {
	if _, err := uuid.Parse(attemptID); err != nil {
		return domain.Attempt{}, nil, domain.ErrNotFound()
	}
	attempt, report, err := s.store.GetReport(ctx, ownerID, attemptID)
	if err != nil {
		return domain.Attempt{}, nil, err
	}
	if q, ok := s.catalog.GetVersion(attempt.QuestionSlug, attempt.QuestionVersion); ok {
		content.PopulateAttemptViews(&attempt, q, s.now())
	}
	return attempt, report, nil
}

func (s *Service) DeleteAttempt(ctx context.Context, ownerID, attemptID string) error {
	if _, err := uuid.Parse(attemptID); err != nil {
		return domain.ErrNotFound()
	}
	if err := s.requireNonAnonymous(ctx, ownerID); err != nil {
		return err
	}
	return s.store.DeleteAttempt(ctx, ownerID, attemptID)
}

func (s *Service) PurgeExpired(ctx context.Context, now time.Time) (int64, error) {
	if s == nil || s.store == nil {
		return 0, nil
	}
	return s.store.PurgeExpired(ctx, now, 200)
}

func (s *Service) SweepExpiredLeases(ctx context.Context, now time.Time) (int64, error) {
	if s == nil || s.store == nil {
		return 0, nil
	}
	return s.store.SweepExpiredLeases(ctx, now, 100)
}

func fingerprintTurn(attemptID string, req domain.TurnRequest) [32]byte {
	canon, _ := json.Marshal(struct {
		AttemptID       string          `json:"attemptId"`
		TurnType        domain.TurnType `json:"turnType"`
		AttemptRevision int64           `json:"attemptRevision"`
		BoardRevision   int64           `json:"boardRevision"`
		Stage           domain.Stage    `json:"stage"`
		Text            string          `json:"text"`
	}{
		AttemptID:       attemptID,
		TurnType:        req.TurnType,
		AttemptRevision: req.AttemptRevision,
		BoardRevision:   req.BoardRevision,
		Stage:           req.Stage,
		Text:            req.Text,
	})
	return sha256.Sum256(canon)
}

// RunTurnStream executes a bounded, idempotent, tool-validated interviewer or debrief turn.
func (s *Service) RunTurnStream(ctx context.Context, ownerID, attemptID string, req domain.TurnRequest, emit func(domain.StreamEvent) error) error {
	started := s.now()
	if !s.Enabled() {
		return domain.ErrDisabled()
	}
	if _, err := uuid.Parse(attemptID); err != nil {
		return domain.ErrNotFound()
	}
	if err := s.requireNonAnonymous(ctx, ownerID); err != nil {
		return err
	}
	req.RequestID = strings.ToLower(strings.TrimSpace(req.RequestID))
	if _, err := uuid.Parse(req.RequestID); err != nil {
		return domain.ErrInvalidRequest("requestId must be a valid UUID.")
	}
	switch req.TurnType {
	case domain.TurnClarification, domain.TurnCheckpoint, domain.TurnFollowUp, domain.TurnDebrief:
	default:
		return domain.ErrInvalidRequest("Unsupported turnType.")
	}
	text, ok := domain.ValidateTextSafe(req.Text, domain.MaxTurnInputRunes)
	if !ok || len(text) > domain.MaxTurnInputBytes {
		return domain.ErrInvalidRequest("Turn text exceeds limits or contains unsafe markup.")
	}
	if req.TurnType != domain.TurnDebrief && req.TurnType != domain.TurnCheckpoint && text == "" {
		return domain.ErrInvalidRequest("Enter a message before sending.")
	}
	req.Text = text
	fp := fingerprintTurn(attemptID, req)

	seq := 0
	send := func(ev domain.StreamEvent) error {
		seq++
		ev.RequestID = req.RequestID
		ev.Sequence = seq
		if emit != nil {
			return emit(ev)
		}
		return nil
	}

	// Resolve DB-configured clarification cap before claiming (non-blocking PK read).
	maxClar := 0
	if req.TurnType == domain.TurnClarification {
		if att, getErr := s.store.GetAttempt(ctx, ownerID, attemptID); getErr == nil {
			lp := s.levelPolicyFor(ctx, att.CandidateLevel)
			maxClar = lp.StagePolicyFor(att.Stage).MaxClarifications
		}
	}

	// Claim lease in a short DB transaction released before outbound network I/O.
	claim, err := s.store.ClaimTurn(ctx, ClaimTurnParams{
		OwnerID:           ownerID,
		AttemptID:         attemptID,
		RequestID:         req.RequestID,
		TurnType:          req.TurnType,
		AttemptRevision:   req.AttemptRevision,
		BoardRevision:     req.BoardRevision,
		Stage:             req.Stage,
		InputText:         req.Text,
		Fingerprint:       fp,
		Chargeable:        true,
		MonthlyCredits:    s.monthlyCredits,
		MaxClarifications: maxClar,
		Now:               started,
	})
	if err != nil {
		return err
	}

	q, ok := s.catalog.GetVersion(claim.Attempt.QuestionSlug, claim.Attempt.QuestionVersion)
	if !ok {
		if claim.Outcome != ClaimReplay {
			_ = s.store.FailTurn(context.Background(), ownerID, attemptID, req.RequestID, claim.LeaseID, domain.CodeNotFound, req.TurnType == domain.TurnDebrief, s.now())
		}
		return domain.ErrNotFound()
	}

	// Replay committed turn directly without re-running the LLM or charging again.
	if claim.Outcome == ClaimReplay {
		content.PopulateAttemptViews(&claim.Attempt, q, s.now())
		var checkpoint *domain.Checkpoint
		if claim.Turn.CheckpointID != nil {
			for i := range claim.Checkpoints {
				if claim.Checkpoints[i].ID == *claim.Turn.CheckpointID {
					checkpoint = &claim.Checkpoints[i]
					break
				}
			}
		}
		_ = send(domain.StreamEvent{
			Event:           "turn.completed",
			AttemptRevision: claim.Attempt.Revision,
			BoardRevision:   claim.Attempt.BoardRevision,
			Turn:            &claim.Turn,
			Checkpoint:      checkpoint,
			Attempt:         &claim.Attempt,
			Report:          claim.Report,
		})
		s.logTurn(attemptID, req.RequestID, req.TurnType, "replay", 0, 0, started, true, nil)
		return nil
	}

	isDebrief := req.TurnType == domain.TurnDebrief
	release, _, err := s.limiter.Acquire(ctx, ownerID)
	if err != nil {
		_ = s.store.FailTurn(context.Background(), ownerID, attemptID, req.RequestID, claim.LeaseID, errCode(err), isDebrief, s.now())
		return err
	}
	defer release()

	if err := send(domain.StreamEvent{
		Event:           "turn.accepted",
		AttemptRevision: claim.Attempt.Revision,
		BoardRevision:   claim.Board.BoardRevision,
		Status:          "accepted",
	}); err != nil {
		_ = s.store.FailTurn(context.Background(), ownerID, attemptID, req.RequestID, claim.LeaseID, "INTERVIEW_CANCELED", isDebrief, s.now())
		return err
	}

	_ = send(domain.StreamEvent{
		Event:           "turn.status",
		AttemptRevision: claim.Attempt.Revision,
		BoardRevision:   claim.Board.BoardRevision,
		Status:          "thinking",
	})

	workflow := s.workflow(isDebrief)
	// Retain time for the transactional commit and terminal event before the lease expires.
	remaining := claim.LeaseExpiresAt.Sub(s.now()) - 5*time.Second
	providerCtx, cancelProvider := context.WithTimeout(ctx, min(workflow.Timeout, remaining))
	defer cancelProvider()

	liveGraph := domain.ProjectBoardGraphFromScene(claim.Board.Scene)
	refIdx := buildEvidenceRefIndex(liveGraph, claim.Checkpoints)
	lp := s.levelPolicyFor(ctx, claim.Attempt.CandidateLevel)
	allCriteria := s.stageCriteriaFor(ctx, q.Slug)
	requiredCriteria := domain.FilterCriteriaForLevel(allCriteria[claim.Attempt.Stage], lp.Level)
	stagePolicy := lp.StagePolicyFor(claim.Attempt.Stage)
	var contextPayload string
	if isDebrief {
		contextPayload = buildDebriefContextJSON(q, claim.Attempt, lp, liveGraph, claim.Checkpoints, claim.Turns)
	} else {
		contextPayload = buildTurnContextJSON(q, claim.Attempt, lp, requiredCriteria, liveGraph, claim.Checkpoints, claim.Turns, req)
	}

	if isDebrief {
		report, output, tel, runErr := s.runDebriefLoop(providerCtx, q, claim.Attempt, lp, liveGraph, claim.Checkpoints, refIdx, contextPayload, req.RequestID, send)
		if runErr != nil {
			code := errCode(runErr)
			_ = s.store.FailTurn(context.Background(), ownerID, attemptID, req.RequestID, claim.LeaseID, code, true, s.now())
			s.logTurn(attemptID, req.RequestID, req.TurnType, code, tel.Rounds, tel.ReadCalls, started, false, runErr)
			_ = send(domain.StreamEvent{Event: "turn.failed", ErrorCode: code, Message: safeFailureMessage(runErr)})
			return nil
		}
		committed, commitErr := s.store.CommitDebrief(ctx, CommitDebriefParams{
			OwnerID: ownerID, AttemptID: attemptID, RequestID: req.RequestID,
			AdmissionMonth: claim.AdmissionMonth, LeaseID: claim.LeaseID, ExpectedRevision: claim.Attempt.Revision,
			Chargeable: true, MonthlyCredits: s.monthlyCredits,
			Report: report, Output: output, Now: s.now(),
		})
		if commitErr != nil {
			code := errCode(commitErr)
			_ = s.store.FailTurn(context.Background(), ownerID, attemptID, req.RequestID, claim.LeaseID, code, true, s.now())
			s.logTurn(attemptID, req.RequestID, req.TurnType, code, tel.Rounds, tel.ReadCalls, started, false, commitErr)
			_ = send(domain.StreamEvent{Event: "turn.failed", ErrorCode: code, Message: safeFailureMessage(commitErr)})
			return nil
		}
		content.PopulateAttemptViews(&committed.Attempt, q, s.now())
		rem, lim := committed.Credits.Remaining, committed.Credits.Limit
		var resetPtr *time.Time
		if !committed.Credits.ResetAt.IsZero() {
			r := committed.Credits.ResetAt.UTC()
			resetPtr = &r
		}
		_ = send(domain.StreamEvent{
			Event: "turn.completed", AttemptRevision: committed.Attempt.Revision,
			BoardRevision: committed.Attempt.BoardRevision, Turn: &committed.Turn,
			Attempt: &committed.Attempt, Report: &committed.Report,
			CreditsRemaining: &rem, CreditsLimit: &lim, CreditsResetAt: resetPtr,
		})
		s.logTurn(attemptID, req.RequestID, req.TurnType, "completed", tel.Rounds, tel.ReadCalls, started, false, nil)
		return nil
	}

	output, tel, runErr := s.runInteractiveLoop(providerCtx, q, claim.Attempt, requiredCriteria, liveGraph, claim.Checkpoints, refIdx, contextPayload, req, send)
	if runErr != nil {
		code := errCode(runErr)
		_ = s.store.FailTurn(context.Background(), ownerID, attemptID, req.RequestID, claim.LeaseID, code, false, s.now())
		s.logTurn(attemptID, req.RequestID, req.TurnType, code, tel.Rounds, tel.ReadCalls, started, false, runErr)
		_ = send(domain.StreamEvent{
			Event: "turn.failed", ErrorCode: code, Message: safeFailureMessage(runErr),
		})
		return nil
	}

	nextCoverage := domain.CloneStageCoverage(claim.Attempt.StageCoverage)
	var advanceTo domain.Stage
	if req.TurnType == domain.TurnCheckpoint {
		nextCoverage = mergeStageCoverage(nextCoverage, claim.Attempt.Stage, output.ItemUpdates)
		missingCount := countMissingCriteria(requiredCriteria, nextCoverage[claim.Attempt.Stage])
		stageCPs := countStageCheckpoints(claim.Attempt.Stage, claim.Checkpoints, req.TurnType)
		budgetHit := stagePolicy.MaxCheckpoints > 0 && stageCPs >= stagePolicy.MaxCheckpoints
		if claim.Attempt.Stage != domain.StageWrapDebrief && (missingCount == 0 || budgetHit) {
			if ns, ok := domain.NextStage(claim.Attempt.Stage); ok {
				advanceTo = ns
				output.ReadyToAdvance = true
				output.StageAdvancedTo = ns
				output.NextQuestion = ""
				output.Reply = stripTrailingQuestionSentences(output.Reply)
			}
		} else {
			output.ReadyToAdvance = false
		}
	}

	var revealID string
	var revealView *domain.RevealedConstraint
	if req.TurnType == domain.TurnCheckpoint && domain.ShouldRevealConstraint(claim.Attempt, claim.Attempt.Stage, false) {
		if cv, ok := q.FindConstraint(claim.Attempt.ConstraintID); ok {
			revealID = cv.ID
			revealView = &domain.RevealedConstraint{
				ID:          cv.ID,
				Title:       cv.Title,
				DisplayText: cv.DisplayText,
				RevealedAt:  s.now(),
			}
		}
	}

	var nextStageHints []domain.HintSpec
	if advanceTo != "" {
		nextStageHints = q.Hints[advanceTo]
	}
	committed, commitErr := s.store.CommitTurn(ctx, CommitTurnParams{
		OwnerID: ownerID, AttemptID: attemptID, RequestID: req.RequestID,
		AdmissionMonth: claim.AdmissionMonth, LeaseID: claim.LeaseID, ExpectedRevision: claim.Attempt.Revision,
		Chargeable: true, MonthlyCredits: s.monthlyCredits,
		Output: output, CreateCheckpoint: req.TurnType == domain.TurnCheckpoint,
		CheckpointStage: claim.Attempt.Stage, CheckpointSummary: req.Text,
		StageCoverage:        nextCoverage,
		AdvanceToStage:       advanceTo,
		RevealConstraintID:   revealID,
		ConstraintView:       revealView,
		CurrentStageHints:    q.Hints[claim.Attempt.Stage],
		NextStageHints:       nextStageHints,
		RevealNextHintOnMiss: req.TurnType == domain.TurnCheckpoint && advanceTo == "" && lp.AutoHintOnMiss && output.Gap != "",
		AutoHintOnConstraint: advanceTo == domain.StageDeepDive && lp.AutoHintOnConstraint,
		Now:                  s.now(),
	})
	if commitErr != nil {
		code := errCode(commitErr)
		_ = s.store.FailTurn(context.Background(), ownerID, attemptID, req.RequestID, claim.LeaseID, code, false, s.now())
		s.logTurn(attemptID, req.RequestID, req.TurnType, code, tel.Rounds, tel.ReadCalls, started, false, commitErr)
		_ = send(domain.StreamEvent{Event: "turn.failed", ErrorCode: code, Message: safeFailureMessage(commitErr)})
		return nil
	}

	content.PopulateAttemptViews(&committed.Attempt, q, s.now())
	rem, lim := committed.Credits.Remaining, committed.Credits.Limit
	var resetPtr *time.Time
	if !committed.Credits.ResetAt.IsZero() {
		r := committed.Credits.ResetAt.UTC()
		resetPtr = &r
	}
	_ = send(domain.StreamEvent{
		Event: "turn.completed", AttemptRevision: committed.Attempt.Revision,
		BoardRevision: committed.Attempt.BoardRevision, Turn: &committed.Turn,
		Attempt: &committed.Attempt, Checkpoint: committed.Checkpoint,
		ConstraintAdded:  committed.Constraint,
		CreditsRemaining: &rem, CreditsLimit: &lim, CreditsResetAt: resetPtr,
	})
	s.logTurn(attemptID, req.RequestID, req.TurnType, "completed", tel.Rounds, tel.ReadCalls, started, false, nil)
	return nil
}

func (s *Service) runInteractiveLoop(
	ctx context.Context,
	q domain.QuestionManifest,
	attempt domain.Attempt,
	requiredCriteria []domain.StageCriterion,
	liveGraph domain.BoardGraph,
	checkpoints []domain.Checkpoint,
	refIdx map[string]domain.FocusRef,
	contextPayload string,
	req domain.TurnRequest,
	send func(domain.StreamEvent) error,
) (domain.TurnOutput, domain.ToolTelemetry, error) {
	var tel domain.ToolTelemetry
	workflow := s.workflow(false)
	messages := []aiDomain.ProviderMessage{
		{Role: "system", Content: workflow.prompt},
		{Role: "user", Content: contextPayload},
	}
	readDefs := readToolDefs(req.TurnType)
	terminalDef := submitInterviewerToolDef()

	for round := 1; round <= domain.MaxProviderRounds; round++ {
		tel.Rounds = round
		tools := append([]aiDomain.ToolDef(nil), readDefs...)
		tools = append(tools, terminalDef)
		forced := ""
		if round == 1 && req.TurnType == domain.TurnClarification && len(readDefs) > 0 {
			// Ensure clarifying questions always check authoritative facts before responding.
			tools = []aiDomain.ToolDef{readDefs[0]}
			forced = toolLookupInterviewFact
		} else if round == domain.MaxProviderRounds {
			tools = []aiDomain.ToolDef{terminalDef}
			forced = toolSubmitInterviewer
		}
		resp, err := s.callStreamTools(ctx, aiDomain.ProviderRequest{
			Mode:           aiDomain.ModeInterview,
			Messages:       messages,
			MaxTokens:      workflow.MaxTokens,
			Provider:       workflow.Provider,
			Model:          workflow.Model,
			Tools:          tools,
			ToolChoice:     "auto",
			ForcedToolName: forced,
		}, func(ev aiDomain.ProviderStreamEvent) error {
			if ev.Kind == "tool_start" {
				_ = send(domain.StreamEvent{Event: "turn.status", Status: statusForTool(ev.ToolName)})
			}
			return nil
		})
		if err != nil {
			return domain.TurnOutput{}, tel, err
		}

		terminalCalls, readCalls, valErr := partitionCalls(resp.ToolCalls, toolSubmitInterviewer, tools)
		if valErr != nil {
			return domain.TurnOutput{}, tel, valErr
		}
		if len(terminalCalls) > 1 {
			return domain.TurnOutput{}, tel, aiDomain.ErrProviderInvalidOutput("Model returned multiple terminal outputs.")
		}
		if len(terminalCalls) == 1 && len(readCalls) == 0 {
			out, err := validateInterviewerOutput(q, attempt, requiredCriteria, req.TurnType, terminalCalls[0].Arguments, refIdx)
			return out, tel, err
		}
		if round == domain.MaxProviderRounds || len(readCalls) == 0 {
			return domain.TurnOutput{}, tel, aiDomain.ErrProviderInvalidOutput("Model did not return a validated interviewer response.")
		}

		messages = append(messages, aiDomain.ProviderMessage{Role: "assistant", ToolCalls: readCalls})
		for _, tc := range readCalls {
			tel.ReadCalls++
			if tel.ReadCalls > domain.MaxReadToolCalls {
				return domain.TurnOutput{}, tel, aiDomain.ErrProviderInvalidOutput("Model exceeded allowed tool read budget.")
			}
			toolResult := executeReadTool(tc.Name, tc.Arguments, q, attempt.Stage, false, liveGraph, checkpoints)
			encoded, _ := json.Marshal(toolResult)
			messages = append(messages, aiDomain.ProviderMessage{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    string(encoded),
			})
		}
	}
	return domain.TurnOutput{}, tel, aiDomain.ErrProviderInvalidOutput("Model did not finish within round budget.")
}

func (s *Service) runDebriefLoop(
	ctx context.Context,
	q domain.QuestionManifest,
	attempt domain.Attempt,
	levelPolicy domain.LevelPolicy,
	liveGraph domain.BoardGraph,
	checkpoints []domain.Checkpoint,
	refIdx map[string]domain.FocusRef,
	contextPayload string,
	requestID string,
	send func(domain.StreamEvent) error,
) (domain.DebriefReport, domain.TurnOutput, domain.ToolTelemetry, error) {
	var tel domain.ToolTelemetry
	workflow := s.workflow(true)
	messages := []aiDomain.ProviderMessage{
		{Role: "system", Content: workflow.prompt},
		{Role: "user", Content: contextPayload},
	}
	terminalDef := submitDebriefToolDef()
	tools := []aiDomain.ToolDef{terminalDef}
	tel.Rounds = 1
	resp, err := s.callStreamTools(ctx, aiDomain.ProviderRequest{
		Mode:           aiDomain.ModeInterview,
		Messages:       messages,
		MaxTokens:      workflow.MaxTokens,
		Provider:       workflow.Provider,
		Model:          workflow.Model,
		Tools:          tools,
		ToolChoice:     "auto",
		ForcedToolName: toolSubmitDebrief,
	}, func(ev aiDomain.ProviderStreamEvent) error {
		if ev.Kind == "tool_start" {
			_ = send(domain.StreamEvent{Event: "turn.status", Status: "reviewing"})
		}
		return nil
	})
	if err != nil {
		return domain.DebriefReport{}, domain.TurnOutput{}, tel, err
	}

	terminalCalls, readCalls, valErr := partitionCalls(resp.ToolCalls, toolSubmitDebrief, tools)
	if valErr != nil {
		return domain.DebriefReport{}, domain.TurnOutput{}, tel, valErr
	}
	if len(terminalCalls) > 1 {
		return domain.DebriefReport{}, domain.TurnOutput{}, tel, aiDomain.ErrProviderInvalidOutput("Model returned multiple debrief outputs.")
	}
	if len(terminalCalls) != 1 || len(readCalls) != 0 {
		return domain.DebriefReport{}, domain.TurnOutput{}, tel, aiDomain.ErrProviderInvalidOutput("Model did not return a validated debrief.")
	}
	report, err := validateDebriefOutput(q, attempt, levelPolicy, requestID, checkpoints, terminalCalls[0].Arguments, refIdx, s.now())
	if err != nil {
		return domain.DebriefReport{}, domain.TurnOutput{}, tel, err
	}
	out := domain.TurnOutput{
		Intent:      "debrief",
		Reply:       report.Summary,
		ReportReady: true,
	}
	return report, out, tel, nil
}

func partitionCalls(calls []aiDomain.ToolCall, terminalName string, allowedTools []aiDomain.ToolDef) (terminal []aiDomain.ToolCall, reads []aiDomain.ToolCall, err error) {
	allowed := make(map[string]bool, len(allowedTools))
	for _, d := range allowedTools {
		allowed[d.Name] = true
	}
	seenIDs := make(map[string]bool, len(calls))
	for _, tc := range calls {
		if len(tc.Arguments) > domain.MaxToolArgBytes {
			return nil, nil, aiDomain.ErrProviderInvalidOutput("Model tool call arguments exceeded size bound.")
		}
		if strings.TrimSpace(tc.ID) == "" || seenIDs[tc.ID] {
			return nil, nil, aiDomain.ErrProviderInvalidOutput("Model returned a duplicate or empty tool call ID.")
		}
		seenIDs[tc.ID] = true
		if !allowed[tc.Name] {
			return nil, nil, aiDomain.ErrProviderInvalidOutput("Model requested a disallowed tool.")
		}
		if tc.Name == terminalName {
			terminal = append(terminal, tc)
		} else {
			reads = append(reads, tc)
		}
	}
	return terminal, reads, nil
}

func executeReadTool(name, argsJSON string, q domain.QuestionManifest, stage domain.Stage, includeFullRubric bool, graph domain.BoardGraph, checkpoints []domain.Checkpoint) any {
	switch name {
	case toolLookupInterviewFact:
		return resolveFacts(q, stage, argsJSON)
	case toolReadBoardEvidence:
		return resolveBoardEvidence(graph, checkpoints, argsJSON)
	case toolReadRecentCheckpoints:
		return resolveRecentCheckpoints(checkpoints, argsJSON)
	case toolGetRubricSlice:
		return resolveRubricSlice(q, stage, includeFullRubric, argsJSON)
	default:
		return map[string]string{"error": "disallowed_tool"}
	}
}

func validateInterviewerOutput(q domain.QuestionManifest, attempt domain.Attempt, requiredCriteria []domain.StageCriterion, turnType domain.TurnType, argsJSON string, refIdx map[string]domain.FocusRef) (domain.TurnOutput, error) {
	var raw struct {
		Intent         string                   `json:"intent"`
		Reply          string                   `json:"reply"`
		Strength       string                   `json:"strength"`
		Gap            string                   `json:"gap"`
		NextQuestion   string                   `json:"nextQuestion"`
		ReadyToAdvance bool                     `json:"readyToAdvance"`
		ItemUpdates    []domain.CriterionUpdate `json:"itemUpdates"`
		FactIDs        []string                 `json:"factIds"`
		EvidenceRefs   []string                 `json:"evidenceRefs"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &raw); err != nil {
		return domain.TurnOutput{}, aiDomain.ErrProviderInvalidOutput("Model returned malformed interviewer output JSON.")
	}
	switch raw.Intent {
	case "clarification", "follow_up", "guided_feedback", "recap":
	default:
		return domain.TurnOutput{}, aiDomain.ErrProviderInvalidOutput("Model returned an unsupported interviewer intent.")
	}
	reply, ok := domain.ValidateTextSafe(raw.Reply, domain.MaxReplyRunes)
	if !ok || reply == "" {
		return domain.TurnOutput{}, aiDomain.ErrProviderInvalidOutput("Model returned an empty or unsafe interviewer reply.")
	}
	strength, ok := domain.ValidateTextSafe(raw.Strength, domain.MaxFeedbackItemRunes)
	if !ok {
		strength = ""
	}
	gap, ok := domain.ValidateTextSafe(raw.Gap, domain.MaxFeedbackItemRunes)
	if !ok {
		gap = ""
	}
	nextQ, ok := domain.ValidateTextSafe(raw.NextQuestion, domain.MaxFeedbackItemRunes)
	if !ok {
		nextQ = ""
	}
	// Attach server-rendered canonical wording for any referenced valid fact IDs allowed at this stage.
	maxStageIdx := domain.StageIndex(attempt.Stage)
	if maxStageIdx < 0 {
		maxStageIdx = 0
	}
	factViews := make([]domain.DisclosedFactView, 0, len(raw.FactIDs))
	factIDs := make([]string, 0, len(raw.FactIDs))
	for _, fid := range raw.FactIDs {
		for _, f := range q.Facts {
			if f.ID == fid && domain.StageIndex(f.RelatedStage) <= maxStageIdx+1 {
				factIDs = append(factIDs, f.ID)
				factViews = append(factViews, domain.DisclosedFactView{
					ID: f.ID, Category: f.Category, Answer: f.CanonicalAnswer,
				})
				break
			}
		}
	}
	allowedItemIDs := make(map[string]bool, len(requiredCriteria))
	for _, it := range requiredCriteria {
		allowedItemIDs[it.ID] = true
	}
	var itemUpdates []domain.CriterionUpdate
	if turnType == domain.TurnCheckpoint && len(raw.ItemUpdates) > 0 {
		itemUpdates = make([]domain.CriterionUpdate, 0, len(raw.ItemUpdates))
		for _, upd := range raw.ItemUpdates {
			if !allowedItemIDs[upd.ID] {
				continue
			}
			if upd.Status != domain.CriterionCovered && upd.Status != domain.CriterionMissing {
				continue
			}
			itemUpdates = append(itemUpdates, upd)
		}
	}
	return domain.TurnOutput{
		Intent:         raw.Intent,
		Reply:          reply,
		Strength:       strength,
		Gap:            gap,
		NextQuestion:   nextQ,
		ItemUpdates:    itemUpdates,
		ReadyToAdvance: raw.ReadyToAdvance && attempt.Stage != domain.StageWrapDebrief && turnType == domain.TurnCheckpoint,
		FactIDs:        factIDs,
		DisclosedFacts: factViews,
		EvidenceRefs:   resolveFocusRefs(raw.EvidenceRefs, refIdx, domain.MaxEvidenceRefs),
	}, nil
}

func validateDebriefOutput(
	q domain.QuestionManifest,
	attempt domain.Attempt,
	levelPolicy domain.LevelPolicy,
	requestID string,
	checkpoints []domain.Checkpoint,
	argsJSON string,
	refIdx map[string]domain.FocusRef,
	now time.Time,
) (domain.DebriefReport, error) {
	var raw struct {
		Summary  string `json:"summary"`
		Criteria []struct {
			DimensionID  string   `json:"dimensionId"`
			Rating       string   `json:"rating"`
			Reason       string   `json:"reason"`
			Alternatives []string `json:"alternatives"`
			EvidenceRefs []string `json:"evidenceRefs"`
		} `json:"criteria"`
		Strengths []struct {
			Title        string   `json:"title"`
			Detail       string   `json:"detail"`
			EvidenceRefs []string `json:"evidenceRefs"`
		} `json:"strengths"`
		Gaps []struct {
			Title        string   `json:"title"`
			Detail       string   `json:"detail"`
			EvidenceRefs []string `json:"evidenceRefs"`
		} `json:"gaps"`
		TradeOffs []struct {
			Title        string   `json:"title"`
			Detail       string   `json:"detail"`
			EvidenceRefs []string `json:"evidenceRefs"`
		} `json:"tradeOffs"`
		NextTargets []struct {
			Kind         string `json:"kind"`
			Title        string `json:"title"`
			Description  string `json:"description"`
			QuestionSlug string `json:"questionSlug"`
		} `json:"nextTargets"`
		UnavailableEvidence []string `json:"unavailableEvidence"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &raw); err != nil {
		return domain.DebriefReport{}, aiDomain.ErrProviderInvalidOutput("Model returned malformed debrief JSON.")
	}
	summary, ok := domain.ValidateTextSafe(raw.Summary, domain.MaxReplyRunes)
	if !ok || summary == "" {
		return domain.DebriefReport{}, aiDomain.ErrProviderInvalidOutput("Model returned an empty or unsafe debrief summary.")
	}

	rawByDim := make(map[string]int, len(raw.Criteria))
	for i, c := range raw.Criteria {
		rawByDim[c.DimensionID] = i
	}
	normalizedWeights := domain.NormalizeRubricWeights(q.Rubric, levelPolicy.RubricMultipliers)
	criteria := make([]domain.CriterionScore, 0, len(q.Rubric))
	for i, dim := range q.Rubric {
		weight := dim.Weight
		if i < len(normalizedWeights) {
			weight = normalizedWeights[i]
		}
		// Never score a rubric dimension whose assigned stage(s) were all skipped without a submitted checkpoint.
		if dimensionStagesAllSkipped(dim.Stages, attempt.SkippedStages, checkpoints) {
			criteria = append(criteria, domain.CriterionScore{
				DimensionID: dim.ID,
				Title:       dim.Title,
				Weight:      weight,
				Rating:      domain.RatingNotObserved,
				Reason:      "Skipped stage — no evidence was scored for this dimension.",
			})
			continue
		}
		idx, found := rawByDim[dim.ID]
		if !found {
			criteria = append(criteria, domain.CriterionScore{
				DimensionID: dim.ID,
				Title:       dim.Title,
				Weight:      weight,
				Rating:      domain.RatingNotObserved,
				Reason:      "Not enough submitted evidence was recorded for this dimension.",
			})
			continue
		}
		rc := raw.Criteria[idx]
		rating := domain.CriterionRating(rc.Rating)
		numeric, validRating := domain.NumericForRating(rating)
		if !validRating {
			return domain.DebriefReport{}, aiDomain.ErrProviderInvalidOutput("Model returned an invalid rubric rating.")
		}
		reason, ok := domain.ValidateTextSafe(rc.Reason, 1000)
		if !ok || reason == "" {
			reason = "See submitted checkpoints for available context."
		}
		alts := make([]string, 0, 3)
		for _, alt := range rc.Alternatives {
			if s, ok := domain.ValidateTextSafe(alt, 280); ok && s != "" && len(alts) < 3 {
				alts = append(alts, s)
			}
		}
		criteria = append(criteria, domain.CriterionScore{
			DimensionID:  dim.ID,
			Title:        dim.Title,
			Weight:       weight,
			Rating:       rating,
			NumericScore: numeric,
			Reason:       reason,
			Alternatives: alts,
			EvidenceRefs: resolveFocusRefs(rc.EvidenceRefs, refIdx, 4),
		})
	}

	mapPoints := func(in []struct {
		Title        string   `json:"title"`
		Detail       string   `json:"detail"`
		EvidenceRefs []string `json:"evidenceRefs"`
	}) []domain.DebriefPoint {
		out := make([]domain.DebriefPoint, 0, len(in))
		for _, item := range in {
			title, okT := domain.ValidateTextSafe(item.Title, 140)
			detail, okD := domain.ValidateTextSafe(item.Detail, domain.MaxFeedbackItemRunes)
			if !okT || !okD || title == "" || detail == "" {
				continue
			}
			out = append(out, domain.DebriefPoint{
				Title:        title,
				Detail:       detail,
				EvidenceRefs: resolveFocusRefs(item.EvidenceRefs, refIdx, 4),
			})
		}
		return out
	}

	targets := make([]domain.NextPracticeTarget, 0, 2)
	for _, nt := range raw.NextTargets {
		if len(targets) >= 2 {
			break
		}
		if nt.Kind != "board_experiment" && nt.Kind != "question" {
			continue
		}
		title, okT := domain.ValidateTextSafe(nt.Title, 140)
		desc, okD := domain.ValidateTextSafe(nt.Description, 400)
		if !okT || !okD || title == "" || desc == "" {
			continue
		}
		targets = append(targets, domain.NextPracticeTarget{
			Kind:         nt.Kind,
			Title:        title,
			Description:  desc,
			QuestionSlug: strings.TrimSpace(nt.QuestionSlug),
		})
	}

	unavailable := make([]string, 0, 6)
	for _, u := range raw.UnavailableEvidence {
		if s, ok := domain.ValidateTextSafe(u, 280); ok && s != "" && len(unavailable) < 6 {
			unavailable = append(unavailable, s)
		}
	}
	if len(attempt.SkippedStages) > 0 {
		for _, st := range attempt.SkippedStages {
			unavailable = append(unavailable, fmt.Sprintf("Stage %s was skipped by the candidate and not observed.", st))
		}
	}
	if attempt.ConstraintRevealedAt == nil {
		unavailable = append(unavailable, "The mid-interview constraint was never revealed before finishing.")
	}

	cpIDs := make([]string, 0, len(checkpoints))
	for _, cp := range checkpoints {
		cpIDs = append(cpIDs, cp.ID)
	}
	evalWeight, totalWeight, agg := domain.ComputeDebriefAggregate(criteria)

	return domain.DebriefReport{
		AttemptID:           attempt.ID,
		QuestionSlug:        q.Slug,
		QuestionTitle:       q.Title,
		QuestionVersion:     q.Version,
		RubricVersion:       q.RubricVersion,
		RequestID:           requestID,
		EvaluatedWeight:     evalWeight,
		TotalWeight:         totalWeight,
		AggregateScore:      agg,
		AggregateScaleMax:   4,
		Summary:             summary,
		Criteria:            criteria,
		Strengths:           mapPoints(raw.Strengths),
		Gaps:                mapPoints(raw.Gaps),
		TradeOffs:           mapPoints(raw.TradeOffs),
		NextTargets:         targets,
		UnavailableEvidence: unavailable,
		CoachingDisclaimer:  domain.CoachingDisclaimer,
		InputCheckpointIDs:  cpIDs,
		CreatedAt:           now,
	}, nil
}

func dimensionStagesAllSkipped(dimStages, skippedStages []domain.Stage, checkpoints []domain.Checkpoint) bool {
	if len(dimStages) == 0 || len(skippedStages) == 0 {
		return false
	}
	skipped := make(map[domain.Stage]bool, len(skippedStages))
	for _, st := range skippedStages {
		skipped[st] = true
	}
	observed := make(map[domain.Stage]bool, len(checkpoints))
	for _, cp := range checkpoints {
		if !cp.Skipped {
			observed[cp.Stage] = true
		}
	}
	for _, st := range dimStages {
		if !skipped[st] || observed[st] {
			return false
		}
	}
	return true
}

func buildTurnContextJSON(
	q domain.QuestionManifest,
	attempt domain.Attempt,
	levelPolicy domain.LevelPolicy,
	requiredCriteria []domain.StageCriterion,
	liveGraph domain.BoardGraph,
	checkpoints []domain.Checkpoint,
	turns []domain.Turn,
	req domain.TurnRequest,
) string {
	startTurn := 0
	if len(turns) > domain.MaxHistoryTurnsWindow {
		startTurn = len(turns) - domain.MaxHistoryTurnsWindow
	}
	recentTurns := make([]map[string]any, 0, domain.MaxHistoryTurnsWindow)
	for _, t := range turns[startTurn:] {
		if t.Status != domain.TurnStatusCompleted || t.Output == nil {
			continue
		}
		recentTurns = append(recentTurns, map[string]any{
			"type":     t.TurnType,
			"input":    truncate(t.InputText, 500),
			"response": truncate(t.Output.Reply, 500),
		})
	}
	var revealed *domain.RevealedConstraint
	if attempt.ConstraintRevealedAt != nil {
		if cv, ok := q.FindConstraint(attempt.ConstraintID); ok {
			revealed = &domain.RevealedConstraint{ID: cv.ID, Title: cv.Title, DisplayText: cv.DisplayText, RevealedAt: *attempt.ConstraintRevealedAt}
		}
	}
	var activePrompt string
	for _, stage := range q.Stages {
		if stage.ID == attempt.Stage {
			activePrompt = stage.Prompt
			break
		}
	}
	var stageObjective string
	for _, stage := range content.StageFlow() {
		if stage.ID == attempt.Stage {
			stageObjective = stage.Detail
			break
		}
	}
	submissionSource := "text_only"
	if req.Text == "" {
		submissionSource = "board_only"
	} else if liveGraph.HasAnswerEvidence() {
		submissionSource = "text_and_board"
	}
	level := effectiveCandidateLevel(attempt.CandidateLevel)
	stagePolicy := levelPolicy.StagePolicyFor(attempt.Stage)
	stageCheckpointCount := countStageCheckpoints(attempt.Stage, checkpoints, req.TurnType)
	clarUsed, _ := countUsageByStage(turns, checkpoints)
	disclosedFactIDs := collectDisclosedFactIDs(turns)
	covForStage := attempt.StageCoverage[attempt.Stage]
	coveredIDs := make([]string, 0)
	missingIDs := make([]string, 0)
	reqItems := make([]map[string]any, 0, len(requiredCriteria))
	for _, it := range requiredCriteria {
		status := domain.CriterionMissing
		if covForStage != nil && covForStage[it.ID] == domain.CriterionCovered {
			status = domain.CriterionCovered
			coveredIDs = append(coveredIDs, it.ID)
		} else {
			missingIDs = append(missingIDs, it.ID)
		}
		reqItems = append(reqItems, map[string]any{
			"id":     it.ID,
			"text":   it.Text,
			"status": status,
		})
	}
	isFinalCheckpoint := req.TurnType == domain.TurnCheckpoint && stagePolicy.MaxCheckpoints > 0 && stageCheckpointCount >= stagePolicy.MaxCheckpoints
	constraintFraming := ""
	if attempt.ConstraintRevealedAt != nil {
		constraintFraming = levelPolicy.ConstraintFraming
	}
	payload := map[string]any{
		"question": map[string]any{
			"slug":    q.Slug,
			"version": q.Version,
			"title":   q.Title,
			"brief":   q.Brief,
		},
		"session": map[string]any{
			"mode":                  attempt.Mode,
			"stage":                 attempt.Stage,
			"activePrompt":          activePrompt,
			"stageObjective":        stageObjective,
			"submissionSource":      submissionSource,
			"skippedStages":         attempt.SkippedStages,
			"turnType":              req.TurnType,
			"boardRevision":         req.BoardRevision,
			"revealedConstraint":    revealed,
			"constraintFraming":     constraintFraming,
			"disclosedFactIds":      disclosedFactIDs,
			"stageCheckpointCount":  stageCheckpointCount,
			"recommendedStageTurns": stagePolicy.MaxCheckpoints,
			"level": map[string]any{
				"id":            level,
				"label":         levelPolicy.Label,
				"focus":         levelPolicy.Expectations.Focus,
				"followUpStyle": levelPolicy.Expectations.FollowUpStyle,
				"debriefBar":    levelPolicy.Expectations.DebriefBar,
			},
			"stagePolicy": map[string]any{
				"maxClarifications":       stagePolicy.MaxClarifications,
				"clarificationsUsed":      clarUsed[attempt.Stage],
				"remainingClarifications": max(0, stagePolicy.MaxClarifications-clarUsed[attempt.Stage]),
				"maxCheckpoints":          stagePolicy.MaxCheckpoints,
				"checkpointsUsed":         stageCheckpointCount,
				"targetMinutes":           stagePolicy.TargetMinutes,
				"isFinalCheckpoint":       isFinalCheckpoint,
			},
			"coverage": map[string]any{
				"requiredItems":  reqItems,
				"coveredItemIds": coveredIDs,
				"missingItemIds": missingIDs,
			},
		},
		"boardGraph":       liveGraph,
		"recentTurns":      recentTurns,
		"candidateMessage": req.Text,
		"checkpointCount":  len(checkpoints),
	}
	encoded, _ := json.Marshal(payload)
	return string(encoded)
}

func buildDebriefContextJSON(
	q domain.QuestionManifest,
	attempt domain.Attempt,
	levelPolicy domain.LevelPolicy,
	liveGraph domain.BoardGraph,
	checkpoints []domain.Checkpoint,
	turns []domain.Turn,
) string {
	const maxDebriefCheckpoints = 12
	startCP := 0
	omittedCheckpoints := 0
	if len(checkpoints) > maxDebriefCheckpoints {
		startCP = len(checkpoints) - maxDebriefCheckpoints
		omittedCheckpoints = startCP
	}
	cpItems := make([]map[string]any, 0, len(checkpoints)-startCP)
	seenNodeKeys := make(map[string]bool)
	seenEdgeKeys := make(map[string]bool)
	for _, cp := range checkpoints[startCP:] {
		addedNodes, addedEdges := diffCompactBoardGraph(cp.Graph, seenNodeKeys, seenEdgeKeys)
		entry := map[string]any{
			"checkpointId":  cp.ID,
			"stage":         cp.Stage,
			"stageRevision": cp.StageRevision,
			"boardRevision": cp.BoardRevision,
			"summaryText":   truncate(cp.SummaryText, 450),
		}
		if cp.Skipped {
			entry["skipped"] = true
		}
		if len(addedNodes) > 0 {
			entry["addedLabels"] = addedNodes
		}
		if len(addedEdges) > 0 {
			entry["addedEdges"] = addedEdges
		}
		cpItems = append(cpItems, entry)
	}

	normalizedWeights := domain.NormalizeRubricWeights(q.Rubric, levelPolicy.RubricMultipliers)
	rubricItems := make([]map[string]any, 0, len(q.Rubric))
	for i, dim := range q.Rubric {
		weight := dim.Weight
		if i < len(normalizedWeights) {
			weight = normalizedWeights[i]
		}
		rubricItems = append(rubricItems, map[string]any{
			"dimensionId":         dim.ID,
			"title":               dim.Title,
			"weight":              weight,
			"stages":              dim.Stages,
			"anchors":             dim.Anchors,
			"alternateApproaches": dim.AlternateApproaches,
			"commonOmissions":     dim.CommonOmissions,
			"minimumEvidence":     dim.MinimumEvidence,
		})
	}

	recentTurns := make([]map[string]any, 0, domain.MaxHistoryTurnsWindow)
	for _, t := range turns {
		if t.Status != domain.TurnStatusCompleted || t.Output == nil || t.TurnType == domain.TurnCheckpoint {
			continue
		}
		recentTurns = append(recentTurns, map[string]any{
			"type":     t.TurnType,
			"stage":    t.Stage,
			"input":    truncate(t.InputText, 300),
			"response": truncate(t.Output.Reply, 300),
		})
	}
	if len(recentTurns) > domain.MaxHistoryTurnsWindow {
		recentTurns = recentTurns[len(recentTurns)-domain.MaxHistoryTurnsWindow:]
	}

	var revealed *domain.RevealedConstraint
	if attempt.ConstraintRevealedAt != nil {
		if cv, ok := q.FindConstraint(attempt.ConstraintID); ok {
			revealed = &domain.RevealedConstraint{ID: cv.ID, Title: cv.Title, DisplayText: cv.DisplayText, RevealedAt: *attempt.ConstraintRevealedAt}
		}
	}
	level := effectiveCandidateLevel(attempt.CandidateLevel)
	payload := map[string]any{
		"question": map[string]any{
			"slug":    q.Slug,
			"version": q.Version,
			"title":   q.Title,
			"brief":   q.Brief,
		},
		"session": map[string]any{
			"mode":               attempt.Mode,
			"stage":              attempt.Stage,
			"skippedStages":      attempt.SkippedStages,
			"revealedConstraint": revealed,
			"rubricVersion":      q.RubricVersion,
			"checkpointCount":    len(checkpoints),
			"omittedCheckpoints": omittedCheckpoints,
			"level": map[string]any{
				"id":         level,
				"label":      levelPolicy.Label,
				"focus":      levelPolicy.Expectations.Focus,
				"debriefBar": levelPolicy.Expectations.DebriefBar,
			},
		},
		"rubric":      rubricItems,
		"checkpoints": cpItems,
		"boardGraph":  compactBoardGraph(liveGraph),
		"recentTurns": recentTurns,
	}
	encoded, _ := json.Marshal(payload)
	return string(encoded)
}

func formatCompactNode(n domain.ProjectedNode) string {
	label := strings.TrimSpace(n.Label)
	if n.ComponentID != "" {
		if label != "" {
			return fmt.Sprintf("%s:%s (%s)", n.Alias, label, n.ComponentID)
		}
		return fmt.Sprintf("%s:(%s)", n.Alias, n.ComponentID)
	}
	return fmt.Sprintf("%s:%s", n.Alias, label)
}

func formatCompactEdge(e domain.ProjectedEdge) string {
	label := strings.TrimSpace(e.Label)
	if label != "" {
		return fmt.Sprintf("%s:%s->%s:%s", e.Alias, e.FromAlias, e.ToAlias, label)
	}
	return fmt.Sprintf("%s:%s->%s", e.Alias, e.FromAlias, e.ToAlias)
}

func compactBoardGraph(g domain.BoardGraph) map[string]any {
	edgeNodes := make(map[string]bool, len(g.Edges)*2)
	edges := make([]string, 0, len(g.Edges))
	for _, e := range g.Edges {
		edgeNodes[e.FromAlias] = true
		edgeNodes[e.ToAlias] = true
		edges = append(edges, formatCompactEdge(e))
	}
	nodes := make([]string, 0, len(g.Nodes))
	for _, n := range g.Nodes {
		if strings.TrimSpace(n.Label) == "" && n.ComponentID == "" && !edgeNodes[n.Alias] {
			continue
		}
		nodes = append(nodes, formatCompactNode(n))
	}
	out := map[string]any{
		"nodes": nodes,
		"edges": edges,
	}
	if g.OmittedNodes > 0 {
		out["omittedNodes"] = g.OmittedNodes
	}
	if g.OmittedEdges > 0 {
		out["omittedEdges"] = g.OmittedEdges
	}
	return out
}

func diffCompactBoardGraph(g domain.BoardGraph, seenNodes, seenEdges map[string]bool) ([]string, []string) {
	var addedNodes []string
	for _, n := range g.Nodes {
		if strings.TrimSpace(n.Label) == "" && n.ComponentID == "" {
			continue
		}
		key := n.Alias + "|" + strings.TrimSpace(n.Label) + "|" + n.ComponentID
		if !seenNodes[key] {
			seenNodes[key] = true
			addedNodes = append(addedNodes, formatCompactNode(n))
		}
	}
	var addedEdges []string
	for _, e := range g.Edges {
		key := e.FromAlias + "->" + e.ToAlias + "|" + strings.TrimSpace(e.Label)
		if !seenEdges[key] {
			seenEdges[key] = true
			addedEdges = append(addedEdges, formatCompactEdge(e))
		}
	}
	return addedNodes, addedEdges
}

func mergeStageCoverage(src domain.StageCoverage, stage domain.Stage, updates []domain.CriterionUpdate) domain.StageCoverage {
	out := domain.CloneStageCoverage(src)
	if len(updates) == 0 {
		return out
	}
	if out[stage] == nil {
		out[stage] = make(map[string]domain.CriterionStatus, len(updates))
	}
	for _, upd := range updates {
		// Once a criterion is covered, keep it covered unless explicitly revisited.
		if out[stage][upd.ID] == domain.CriterionCovered && upd.Status == domain.CriterionMissing {
			continue
		}
		out[stage][upd.ID] = upd.Status
	}
	return out
}

func countMissingCriteria(required []domain.StageCriterion, cov map[string]domain.CriterionStatus) int {
	if len(required) == 0 {
		return 1 // Without configured criteria, rely on maxCheckpoints budget rather than auto-advancing on turn 1.
	}
	missing := 0
	for _, it := range required {
		if cov == nil || cov[it.ID] != domain.CriterionCovered {
			missing++
		}
	}
	return missing
}

func effectiveCandidateLevel(level domain.CandidateLevel) domain.CandidateLevel {
	if domain.IsValidCandidateLevel(level) {
		return level
	}
	return domain.LevelMid
}

func countStageCheckpoints(stage domain.Stage, checkpoints []domain.Checkpoint, turnType domain.TurnType) int {
	count := 0
	for _, cp := range checkpoints {
		if !cp.Skipped && cp.Stage == stage {
			count++
		}
	}
	if turnType == domain.TurnCheckpoint {
		count++
	}
	return count
}

func collectDisclosedFactIDs(turns []domain.Turn) []string {
	seen := make(map[string]bool)
	out := make([]string, 0)
	for _, t := range turns {
		if t.Status != domain.TurnStatusCompleted || t.Output == nil {
			continue
		}
		for _, fid := range t.Output.FactIDs {
			if fid != "" && !seen[fid] {
				seen[fid] = true
				out = append(out, fid)
			}
		}
	}
	return out
}

func truncate(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

// stripTrailingQuestionSentences removes dangling question sentences from reply
// when the server is deterministically auto-advancing past a completed stage.
func stripTrailingQuestionSentences(reply string) string {
	trimmed := strings.TrimSpace(reply)
	if !strings.Contains(trimmed, "?") {
		return trimmed
	}
	var kept []string
	start := 0
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] == '.' || trimmed[i] == '!' || trimmed[i] == '?' || trimmed[i] == '\n' {
			// Skip sentence boundary inside URL query strings like ?status=foo.
			if trimmed[i] == '?' && i+1 < len(trimmed) && trimmed[i+1] != ' ' && trimmed[i+1] != '\n' && trimmed[i+1] != '\t' {
				continue
			}
			part := strings.TrimSpace(trimmed[start : i+1])
			if part != "" && !strings.HasSuffix(part, "?") {
				kept = append(kept, part)
			}
			start = i + 1
		}
	}
	if start < len(trimmed) {
		part := strings.TrimSpace(trimmed[start:])
		if part != "" && !strings.HasSuffix(part, "?") {
			kept = append(kept, part)
		}
	}
	if len(kept) == 0 {
		return "Checkpoint recorded—moving to the next step."
	}
	return strings.Join(kept, " ")
}

func statusForTool(name string) string {
	switch name {
	case toolLookupInterviewFact:
		return "checking_facts"
	case toolReadBoardEvidence:
		return "reading_board"
	case toolReadRecentCheckpoints:
		return "reading_history"
	case toolGetRubricSlice:
		return "checking_rubric"
	default:
		return "drafting"
	}
}

func errCode(err error) string {
	var appErr *appErrors.AppError
	if errors.As(err, &appErr) {
		return appErr.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return aiDomain.CodeTimeout
	}
	if errors.Is(err, context.Canceled) {
		return "INTERVIEW_CANCELED"
	}
	return aiDomain.CodeProviderError
}

func safeFailureMessage(err error) string {
	var appErr *appErrors.AppError
	if errors.As(err, &appErr) && appErr.Message != "" {
		return appErr.Message
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "The interview turn timed out. Your board is safe—try again."
	}
	return "Nib couldn't finish this turn. Your board is safe—try again."
}

func isRetryableProviderError(err error) bool {
	var provErr *aiDomain.ProviderError
	if !errors.As(err, &provErr) {
		return false
	}
	if provErr.StatusCode == http.StatusTooManyRequests {
		return false
	}
	if provErr.Reason == "http_400_tool_use_failed" {
		return true
	}
	return provErr.StatusCode >= 500 && provErr.StatusCode <= 504
}

func (s *Service) callStreamTools(ctx context.Context, req aiDomain.ProviderRequest, emit func(aiDomain.ProviderStreamEvent) error) (aiDomain.ProviderResponse, error) {
	resp, err := s.generator.StreamTools(ctx, req, emit)
	if err == nil || ctx.Err() != nil || !isRetryableProviderError(err) {
		return resp, err
	}
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) < 6*time.Second {
		return resp, err
	}
	return s.generator.StreamTools(ctx, req, emit)
}

func (s *Service) logTurn(attemptID, requestID string, turnType domain.TurnType, outcome string, rounds, readCalls int, started time.Time, replay bool, cause error) {
	statusClass := "2xx"
	if outcome != "completed" && outcome != "replay" {
		statusClass = "err"
	}
	attrs := []any{
		"attempt_id", attemptID,
		"request_id", requestID,
		"turn_type", string(turnType),
		"outcome", outcome,
		"rounds", rounds,
		"read_calls", readCalls,
		"elapsed_ms", time.Since(started).Milliseconds(),
		"status_class", statusClass,
		"replay", replay,
	}
	if rounds > 0 {
		workflow := s.workflow(turnType == domain.TurnDebrief)
		attrs = append(attrs, "provider", workflow.Provider, "model", workflow.Model, "prompt_version", workflow.version)
	}
	var provErr *aiDomain.ProviderError
	if cause != nil && errors.As(cause, &provErr) {
		if provErr.StatusCode > 0 {
			attrs = append(attrs, "provider_status", provErr.StatusCode)
		}
		if provErr.Reason != "" {
			attrs = append(attrs, "provider_reason", provErr.Reason)
		}
	}
	s.logger.Info("interview_turn", attrs...)
}

var _ = http.StatusOK
