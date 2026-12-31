package application

import (
	"context"
	"encoding/json"
	"time"

	aiDomain "github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/modules/interview/domain"
)

// ToolStreamGenerator abstracts a multi-round tool-capable LLM provider.
type ToolStreamGenerator interface {
	StreamTools(ctx context.Context, req aiDomain.ProviderRequest, emit func(aiDomain.ProviderStreamEvent) error) (aiDomain.ProviderResponse, error)
}

// Limiter reuses Drawbit's distributed Redis rate limiter and concurrency admission.
type Limiter interface {
	Acquire(ctx context.Context, userID string) (release func(), retryAfter time.Duration, err error)
}

// ClaimOutcome identifies whether a turn claim starts new work or replays committed state.
type ClaimOutcome int

const (
	ClaimGranted ClaimOutcome = iota
	ClaimReplay
)

// ClaimTurnParams carries verified preconditions for claiming a turn lease.
type ClaimTurnParams struct {
	OwnerID           string
	AttemptID         string
	RequestID         string
	TurnType          domain.TurnType
	AttemptRevision   int64
	BoardRevision     int64
	Stage             domain.Stage
	InputText         string
	Fingerprint       [32]byte
	Chargeable        bool
	MonthlyCredits    int
	MaxClarifications int
	Now               time.Time
}

// ClaimTurnResult returns the claimed lease context or a committed replay.
type ClaimTurnResult struct {
	Outcome        ClaimOutcome
	LeaseID        string
	LeaseExpiresAt time.Time
	AdmissionMonth string
	Turn           domain.Turn
	Attempt        domain.Attempt
	Board          domain.Board
	Checkpoints    []domain.Checkpoint
	Turns          []domain.Turn
	Report         *domain.DebriefReport
	Credits        aiDomain.CreditState
}

// CommitTurnParams commits a validated interactive turn, optional checkpoint, coverage, auto-advance, constraint reveal, and quota debit atomically.
type CommitTurnParams struct {
	OwnerID              string
	AttemptID            string
	RequestID            string
	AdmissionMonth       string
	LeaseID              string
	ExpectedRevision     int64
	Chargeable           bool
	MonthlyCredits       int
	Output               domain.TurnOutput
	CreateCheckpoint     bool
	CheckpointStage      domain.Stage
	CheckpointSummary    string
	StageCoverage        domain.StageCoverage
	AdvanceToStage       domain.Stage
	RevealConstraintID   string
	ConstraintView       *domain.RevealedConstraint
	CurrentStageHints    []domain.HintSpec
	NextStageHints       []domain.HintSpec
	RevealNextHintOnMiss bool
	AutoHintOnConstraint bool
	Now                  time.Time
}

// CommitTurnResult returns the authoritative committed state.
type CommitTurnResult struct {
	Attempt    domain.Attempt
	Turn       domain.Turn
	Checkpoint *domain.Checkpoint
	Constraint *domain.RevealedConstraint
	Credits    aiDomain.CreditState
}

// CommitDebriefParams stores the immutable debrief report and marks the attempt completed atomically.
type CommitDebriefParams struct {
	OwnerID          string
	AttemptID        string
	RequestID        string
	AdmissionMonth   string
	LeaseID          string
	ExpectedRevision int64
	Chargeable       bool
	MonthlyCredits   int
	Report           domain.DebriefReport
	Output           domain.TurnOutput
	Now              time.Time
}

// CommitDebriefResult returns the completed attempt, debrief report, and updated credits.
type CommitDebriefResult struct {
	Attempt domain.Attempt
	Turn    domain.Turn
	Report  domain.DebriefReport
	Credits aiDomain.CreditState
}

// CreateAttemptParams inserts a fresh blank attempt with pinned immutable question metadata.
type CreateAttemptParams struct {
	OwnerID         string
	ClientStartID   string
	Mode            domain.Mode
	CandidateLevel  domain.CandidateLevel
	QuestionSlug    string
	QuestionVersion int
	PolicyVersion   int
	RubricVersion   int
	ConstraintID    string
	Now             time.Time
}

// SaveBoardParams performs a CAS update on an attempt-owned board.
type SaveBoardParams struct {
	OwnerID           string
	AttemptID         string
	BaseBoardRevision int64
	Scene             json.RawMessage
	ElementCount      int
	Now               time.Time
}

// CatalogQuery defines validated DB-backed browse, search, filter, sort, and cursor options.
type CatalogQuery struct {
	Search     string
	Difficulty domain.Difficulty
	Topic      domain.Topic
	Status     string // "" | "not_started" | "in_progress" | "completed" | "bookmarked"
	Sort       string // "" | "recommended" | "difficulty" | "duration" | "recent"
	MaxMinutes int
	Limit      int
	Cursor     string
}

// CatalogListResult holds public published questions, upcoming teasers, and cursor metadata.
type CatalogListResult struct {
	Questions []domain.PublicQuestionSummary
	Upcoming  []domain.UpcomingQuestionSummary
	Page      domain.PageInfo
}

// ApplyActionParams runs a deterministic non-AI state machine transition.
type ApplyActionParams struct {
	OwnerID           string
	AttemptID         string
	Action            domain.ActionType
	ExpectedRevision  int64
	ExpectedHintCount *int
	TargetStage       domain.Stage
	StageHints        []domain.HintSpec
	HintStage         domain.Stage
	ConstraintView    *domain.RevealedConstraint
	Now               time.Time
}

// Store owns owner-scoped PostgreSQL persistence, public catalog reads, progress rollups, and atomic quota settlement.
type Store interface {
	SeedCatalog(ctx context.Context, manifests []domain.QuestionManifest, now time.Time) error
	SeedPolicies(ctx context.Context, levels []domain.LevelPolicy, criteria map[string]map[domain.Stage][]domain.StageCriterion, now time.Time) error
	ListLevelPolicies(ctx context.Context) ([]domain.LevelPolicy, error)
	ListStageCriteria(ctx context.Context, questionSlug string) (map[domain.Stage][]domain.StageCriterion, error)
	ListCatalogQuestions(ctx context.Context, ownerID string, query CatalogQuery, now time.Time) (CatalogListResult, error)
	GetCatalogQuestion(ctx context.Context, ownerID, slug string, version int) (domain.PublicQuestion, error)
	SetQuestionBookmark(ctx context.Context, ownerID, slug string, bookmarked bool, now time.Time) (domain.UserQuestionProgress, error)
	GetUserProgressSummary(ctx context.Context, ownerID string) (domain.UserProgressSummary, error)
	GetUserProgressDashboard(ctx context.Context, ownerID string, now time.Time) (domain.UserProgressDashboard, error)
	IsNonAnonymousAccount(ctx context.Context, userID string) (bool, error)

	CreateAttempt(ctx context.Context, p CreateAttemptParams) (domain.Attempt, domain.Board, error)
	ListAttempts(ctx context.Context, ownerID string, limit int) ([]domain.AttemptSummary, error)
	GetLatestAttemptByQuestion(ctx context.Context, ownerID string) (map[string]domain.AttemptSummary, error)
	GetAttempt(ctx context.Context, ownerID, attemptID string) (domain.Attempt, error)
	GetRoomData(ctx context.Context, ownerID, attemptID string) (domain.Attempt, domain.Board, []domain.Checkpoint, []domain.Turn, *domain.DebriefReport, error)
	GetTurnByRequestID(ctx context.Context, ownerID, attemptID, requestID string) (domain.Turn, domain.Attempt, *domain.DebriefReport, error)
	GetReport(ctx context.Context, ownerID, attemptID string) (domain.Attempt, *domain.DebriefReport, error)
	SaveBoard(ctx context.Context, p SaveBoardParams) (domain.Board, int64, error)
	ApplyAction(ctx context.Context, p ApplyActionParams) (domain.Attempt, *domain.Checkpoint, error)
	ClaimTurn(ctx context.Context, p ClaimTurnParams) (ClaimTurnResult, error)
	CommitTurn(ctx context.Context, p CommitTurnParams) (CommitTurnResult, error)
	CommitDebrief(ctx context.Context, p CommitDebriefParams) (CommitDebriefResult, error)
	FailTurn(ctx context.Context, ownerID, attemptID, requestID, leaseID, errorCode string, isDebrief bool, now time.Time) error
	RevealConstraint(ctx context.Context, ownerID, attemptID, constraintID string, now time.Time) (bool, error)
	DeleteAttempt(ctx context.Context, ownerID, attemptID string) error
	HasActivePlus(ctx context.Context, userID string) (bool, error)
	SweepExpiredLeases(ctx context.Context, now time.Time, batchLimit int) (int64, error)
	PurgeExpired(ctx context.Context, now time.Time, batchLimit int) (int64, error)
}
