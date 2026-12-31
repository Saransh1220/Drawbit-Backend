package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

type Mode string

const (
	ModeGuided Mode = "guided"
	ModeMock   Mode = "mock"
)

type CandidateLevel string

const (
	LevelJunior CandidateLevel = "junior"
	LevelMid    CandidateLevel = "mid"
	LevelSenior CandidateLevel = "senior"
)

func IsValidCandidateLevel(l CandidateLevel) bool {
	switch l {
	case LevelJunior, LevelMid, LevelSenior:
		return true
	default:
		return false
	}
}

type AttemptStatus string

const (
	StatusActive     AttemptStatus = "active"
	StatusFinalizing AttemptStatus = "finalizing"
	StatusCompleted  AttemptStatus = "completed"
)

type Stage string

const (
	StageBriefClarify    Stage = "brief_clarify"
	StageInterfacesData  Stage = "interfaces_data"
	StageHighLevelDesign Stage = "high_level_design"
	StageDeepDive        Stage = "deep_dive"
	StageWrapDebrief     Stage = "wrap_debrief"
)

var StageOrder = []Stage{
	StageBriefClarify,
	StageInterfacesData,
	StageHighLevelDesign,
	StageDeepDive,
	StageWrapDebrief,
}

type ReportStatus string

const (
	ReportNone    ReportStatus = "none"
	ReportPending ReportStatus = "pending"
	ReportReady   ReportStatus = "ready"
	ReportFailed  ReportStatus = "failed"
)

type TurnType string

const (
	TurnClarification    TurnType = "clarification"
	TurnCheckpoint       TurnType = "checkpoint"
	TurnFollowUp         TurnType = "follow_up"
	TurnDebrief          TurnType = "debrief"
	TurnSystemConstraint TurnType = "system_constraint"
)

type TurnStatus string

const (
	TurnStatusPending   TurnStatus = "pending"
	TurnStatusCompleted TurnStatus = "completed"
	TurnStatusFailed    TurnStatus = "failed"
)

type Difficulty string

const (
	DifficultyFoundations  Difficulty = "foundations"
	DifficultyIntermediate Difficulty = "intermediate"
	DifficultyAdvanced     Difficulty = "advanced"
)

type Topic string

const (
	TopicFundamentals Topic = "fundamentals"
	TopicAsync        Topic = "async"
	TopicStorage      Topic = "storage"
	TopicRealtime     Topic = "realtime"
	TopicReliability  Topic = "reliability"
)

type LifecycleStatus string

const (
	LifecycleDraft           LifecycleStatus = "draft"
	LifecycleUpcoming        LifecycleStatus = "upcoming"
	LifecyclePublished       LifecycleStatus = "published"
	LifecycleWithdrawn       LifecycleStatus = "withdrawn"
	LifecycleSafetyWithdrawn LifecycleStatus = "safety_withdrawn"
)

type ActionType string

const (
	ActionPause                 ActionType = "pause"
	ActionResume                ActionType = "resume"
	ActionAcknowledgeConstraint ActionType = "acknowledge_constraint"
	ActionShowHint              ActionType = "show_hint"
	ActionAdvanceStage          ActionType = "advance_stage"
	ActionSkipStage             ActionType = "skip_stage"
	ActionReturnPreviousStage   ActionType = "return_previous_stage"
	ActionFinish                ActionType = "finish"
	ActionHeartbeat             ActionType = "heartbeat"
)

const (
	PolicyVersion = 1

	MaxActiveAttemptsPerAccount = 3
	MaxBoardBytes               = 512 << 10 // 512 KiB
	MaxBoardElements            = 500
	MaxBoardNotes               = 50
	MaxBoardCoord               = 50000.0
	MaxBoardStrokePoints        = 2000
	MaxBoardStringRunes         = 2000
	MaxElementIDLength          = 128

	MaxProjectedNodes           = 75
	MaxProjectedEdges           = 150
	MaxNodeLabelRunes           = 200
	MaxTextNodeLabelRunes       = 1000
	MaxTotalProjectedLabelRunes = 12000
	MaxEdgeLabelRunes           = 120
	MaxTurnInputRunes           = 4000
	MaxTurnInputBytes           = 16000
	MaxReplyRunes               = 1600
	MaxFeedbackItemRunes        = 600
	MaxRecentCheckpoints        = 3
	MaxHistoryTurnsWindow       = 8
	MaxEvidenceRefs             = 8
	MaxProviderRounds           = 2
	MaxReadToolCalls            = 3
	MaxToolArgBytes             = 16 << 10

	PendingTurnLeaseTTL         = 60 * time.Second
	IncompleteAttemptTTL        = 7 * 24 * time.Hour
	CompletedAttemptTTL         = 90 * 24 * time.Hour
	DefaultMaxActiveSegmentSecs = 4 * 60 * 60 // 4 hours continuous warning threshold
)

// ExampleFormat describes a candidate-safe structural answer template for a stage.
type ExampleFormat struct {
	Label string   `json:"label"`
	Lines []string `json:"lines"`
}

// UserQuestionProgress summarizes a user's authoritative progress for one question.
type UserQuestionProgress struct {
	Status             string     `json:"status"` // "not_started" | "in_progress" | "completed"
	AttemptCount       int        `json:"attemptCount"`
	CompletedCount     int        `json:"completedCount"`
	BestScore          *float64   `json:"bestScore,omitempty"`
	BestEvaluatedWt    *int       `json:"bestEvaluatedWeight,omitempty"`
	LastAttemptID      string     `json:"lastAttemptId,omitempty"`
	LastAttemptStatus  string     `json:"lastAttemptStatus,omitempty"`
	LastStage          Stage      `json:"lastStage,omitempty"`
	TotalActiveSeconds int        `json:"totalActiveSeconds"`
	LastPracticedAt    *time.Time `json:"lastPracticedAt,omitempty"`
	CompletedAt        *time.Time `json:"completedAt,omitempty"`
	Bookmarked         bool       `json:"bookmarked"`
}

// PublicQuestionSummary is safe to return in list/browse APIs and never exposes private fields.
type PublicQuestionSummary struct {
	Slug              string                `json:"slug"`
	Version           int                   `json:"version"`
	Title             string                `json:"title"`
	Difficulty        Difficulty            `json:"difficulty"`
	EstimatedMinutes  int                   `json:"estimatedMinutes"`
	Topics            []Topic               `json:"topics"`
	Summary           string                `json:"summary"`
	LifecycleStatus   LifecycleStatus       `json:"lifecycleStatus"`
	SortOrder         int                   `json:"sortOrder"`
	LastAttemptStatus *AttemptSummary       `json:"lastAttemptStatus,omitempty"`
	UserProgress      *UserQuestionProgress `json:"userProgress,omitempty"`
}

// UpcomingQuestionSummary exposes authored upcoming topics without runnable versions.
type UpcomingQuestionSummary struct {
	Slug             string          `json:"slug"`
	Title            string          `json:"title"`
	Difficulty       Difficulty      `json:"difficulty"`
	EstimatedMinutes int             `json:"estimatedMinutes"`
	Topics           []Topic         `json:"topics"`
	Summary          string          `json:"summary"`
	LifecycleStatus  LifecycleStatus `json:"lifecycleStatus"`
	SortOrder        int             `json:"sortOrder"`
}

// PublicStageSpec describes candidate-facing stage goals and tailored guidance.
type PublicStageSpec struct {
	ID               Stage          `json:"id"`
	Title            string         `json:"title"`
	Goal             string         `json:"goal"`
	Prompt           string         `json:"prompt"`
	SkipAllowed      bool           `json:"skipAllowed"`
	Checklist        []string       `json:"checklist,omitempty"`
	StarterQuestions []string       `json:"starterQuestions,omitempty"`
	ExampleFormat    *ExampleFormat `json:"exampleFormat,omitempty"`
	Tip              string         `json:"tip,omitempty"`
}

// PublicReference links to original Drawbit lessons or public reading.
type PublicReference struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// PublicQuestion is the candidate-facing projection pinned at attempt start.
type PublicQuestion struct {
	Slug                 string            `json:"slug"`
	Version              int               `json:"version"`
	Title                string            `json:"title"`
	Difficulty           Difficulty        `json:"difficulty"`
	EstimatedMinutes     int               `json:"estimatedMinutes"`
	Topics               []Topic           `json:"topics"`
	Brief                string            `json:"brief"`
	StartingInstructions string            `json:"startingInstructions"`
	CandidateGoals       []string          `json:"candidateGoals"`
	Stages               []PublicStageSpec `json:"stages"`
	HintCounts           map[Stage]int     `json:"hintCounts"`
	References           []PublicReference `json:"references,omitempty"`
	PolicyVersion        int               `json:"policyVersion"`
	RubricVersion        int               `json:"rubricVersion"`
	ModesAvailable       []Mode            `json:"modesAvailable"`
	LifecycleStatus      LifecycleStatus   `json:"lifecycleStatus"`
}

// PrivateFact holds interviewer-only ground truth retrieved via allowlisted tool calls.
type PrivateFact struct {
	ID               string   `json:"id"`
	Category         string   `json:"category"`
	Topics           []string `json:"topics"`
	CanonicalAnswer  string   `json:"canonicalAnswer"`
	RelatedStage     Stage    `json:"relatedStage"`
	DisclosurePolicy string   `json:"disclosurePolicy"` // "on_request" | "open_choice" | "out_of_scope"
}

// HintSpec holds ordered authored nudges unlocked free of charge in Guided mode.
type HintSpec struct {
	ID    string `json:"id"`
	Order int    `json:"order"`
	Text  string `json:"text"`
}

// RequirementExamples gives a candidate starting points after unlocking a hint.
type RequirementExamples struct {
	Functional    string `json:"functional"`
	NonFunctional string `json:"nonFunctional"`
}

// ConstraintVariant defines one deterministic twist revealed after HLD baseline submission.
type ConstraintVariant struct {
	ID                 string   `json:"id"`
	EligibleAfterStage Stage    `json:"eligibleAfterStage"`
	Title              string   `json:"title"`
	DisplayText        string   `json:"displayText"`
	ExpectedReasoning  string   `json:"expectedReasoning"`
	ScoringAnchors     []string `json:"scoringAnchors"`
}

// RubricDimension defines a weighted evaluation dimension with behavioral anchors.
type RubricDimension struct {
	ID                  string            `json:"id"`
	Title               string            `json:"title"`
	Weight              int               `json:"weight"` // Integer percent; dimensions sum to 100.
	Stages              []Stage           `json:"stages"`
	Anchors             map[string]string `json:"anchors"` // keys "1","2","3","4"
	AlternateApproaches []string          `json:"alternateApproaches"`
	CommonOmissions     []string          `json:"commonOmissions"`
	MinimumEvidence     string            `json:"minimumEvidence"`
	FollowUpFocus       string            `json:"followUpFocus"`
}

// QuestionManifest is the full backend-only authored versioned question record.
type QuestionManifest struct {
	Slug                 string               `json:"slug"`
	Version              int                  `json:"version"`
	PolicyVersion        int                  `json:"policyVersion"`
	RubricVersion        int                  `json:"rubricVersion"`
	Published            bool                 `json:"published"`
	LifecycleStatus      LifecycleStatus      `json:"lifecycleStatus,omitempty"`
	SortOrder            int                  `json:"sortOrder,omitempty"`
	Title                string               `json:"title"`
	Difficulty           Difficulty           `json:"difficulty"`
	EstimatedMinutes     int                  `json:"estimatedMinutes"`
	Topics               []Topic              `json:"topics"`
	Summary              string               `json:"summary"`
	Brief                string               `json:"brief"`
	StartingInstructions string               `json:"startingInstructions"`
	CandidateGoals       []string             `json:"candidateGoals"`
	Stages               []PublicStageSpec    `json:"stages"`
	References           []PublicReference    `json:"references,omitempty"`
	Facts                []PrivateFact        `json:"facts"`
	Constraints          []ConstraintVariant  `json:"constraints"`
	Hints                map[Stage][]HintSpec `json:"hints"`
	Rubric               []RubricDimension    `json:"rubric"`
	NextPracticeSlugs    []string             `json:"nextPracticeSlugs,omitempty"`
}

// EffectiveLifecycleStatus normalizes legacy Published boolean manifests.
func (q QuestionManifest) EffectiveLifecycleStatus() LifecycleStatus {
	if q.LifecycleStatus != "" {
		return q.LifecycleStatus
	}
	if q.Published {
		return LifecyclePublished
	}
	return LifecycleDraft
}

// Checksum returns a deterministic SHA-256 hex digest of the manifest for immutable version verification.
func (q QuestionManifest) Checksum() string {
	raw, _ := json.Marshal(q)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ComputeHintCounts returns total authored hints per stage without exposing hint strings.
func (q QuestionManifest) ComputeHintCounts() map[Stage]int {
	counts := make(map[Stage]int, len(StageOrder))
	for _, st := range StageOrder {
		counts[st] = len(q.Hints[st])
	}
	return counts
}

// ProjectPublic strips all private interviewer facts, rubrics, hints, and unrevealed constraints.
func (q QuestionManifest) ProjectPublic() PublicQuestion {
	stages := make([]PublicStageSpec, len(q.Stages))
	for i, st := range q.Stages {
		copySt := st
		copySt.Checklist = append([]string(nil), st.Checklist...)
		copySt.StarterQuestions = append([]string(nil), st.StarterQuestions...)
		if st.ExampleFormat != nil {
			copySt.ExampleFormat = &ExampleFormat{
				Label: st.ExampleFormat.Label,
				Lines: append([]string(nil), st.ExampleFormat.Lines...),
			}
		}
		stages[i] = copySt
	}
	return PublicQuestion{
		Slug:                 q.Slug,
		Version:              q.Version,
		Title:                q.Title,
		Difficulty:           q.Difficulty,
		EstimatedMinutes:     q.EstimatedMinutes,
		Topics:               append([]Topic(nil), q.Topics...),
		Brief:                q.Brief,
		StartingInstructions: q.StartingInstructions,
		CandidateGoals:       append([]string(nil), q.CandidateGoals...),
		Stages:               stages,
		HintCounts:           q.ComputeHintCounts(),
		References:           append([]PublicReference(nil), q.References...),
		PolicyVersion:        q.PolicyVersion,
		RubricVersion:        q.RubricVersion,
		ModesAvailable:       []Mode{ModeGuided},
		LifecycleStatus:      q.EffectiveLifecycleStatus(),
	}
}

func (q QuestionManifest) ProjectSummary(last *AttemptSummary, progress *UserQuestionProgress) PublicQuestionSummary {
	return PublicQuestionSummary{
		Slug:              q.Slug,
		Version:           q.Version,
		Title:             q.Title,
		Difficulty:        q.Difficulty,
		EstimatedMinutes:  q.EstimatedMinutes,
		Topics:            append([]Topic(nil), q.Topics...),
		Summary:           q.Summary,
		LifecycleStatus:   q.EffectiveLifecycleStatus(),
		SortOrder:         q.SortOrder,
		LastAttemptStatus: last,
		UserProgress:      progress,
	}
}

func (q QuestionManifest) FindConstraint(id string) (ConstraintVariant, bool) {
	for _, c := range q.Constraints {
		if c.ID == id {
			return c, true
		}
	}
	return ConstraintVariant{}, false
}

// AttemptSummary gives compact history status on question library cards and lists.
type AttemptSummary struct {
	ID             string         `json:"id"`
	QuestionSlug   string         `json:"questionSlug"`
	QuestionTitle  string         `json:"questionTitle,omitempty"`
	QuestionVer    int            `json:"questionVersion"`
	Mode           Mode           `json:"mode"`
	CandidateLevel CandidateLevel `json:"candidateLevel"`
	Status         AttemptStatus  `json:"status"`
	Stage          Stage          `json:"stage"`
	ReportStatus   ReportStatus   `json:"reportStatus"`
	Paused         bool           `json:"paused"`
	ElapsedSec     int            `json:"elapsedSeconds"`
	UpdatedAt      time.Time      `json:"updatedAt"`
	CreatedAt      time.Time      `json:"createdAt"`
}

// RevealedConstraint is the public projection shown only after deterministic reveal.
type RevealedConstraint struct {
	ID             string     `json:"id"`
	Title          string     `json:"title"`
	DisplayText    string     `json:"displayText"`
	RevealedAt     time.Time  `json:"revealedAt"`
	AcknowledgedAt *time.Time `json:"acknowledgedAt,omitempty"`
}

// Attempt is the authoritative owner-scoped session state.
type Attempt struct {
	ID                       string               `json:"id"`
	OwnerID                  string               `json:"-"`
	ClientStartID            string               `json:"-"`
	Mode                     Mode                 `json:"mode"`
	CandidateLevel           CandidateLevel       `json:"candidateLevel"`
	QuestionSlug             string               `json:"questionSlug"`
	QuestionVersion          int                  `json:"questionVersion"`
	PolicyVersion            int                  `json:"policyVersion"`
	RubricVersion            int                  `json:"rubricVersion"`
	Status                   AttemptStatus        `json:"status"`
	Stage                    Stage                `json:"stage"`
	CompletedStages          []Stage              `json:"completedStages"`
	SkippedStages            []Stage              `json:"skippedStages"`
	StageCoverage            StageCoverage        `json:"stageCoverage,omitempty"`
	Revision                 int64                `json:"revision"`
	TimerMode                string               `json:"timerMode"`
	ActiveSeconds            int                  `json:"-"`
	ActiveSince              *time.Time           `json:"-"`
	LastHeartbeatAt          *time.Time           `json:"lastHeartbeatAt,omitempty"`
	ActiveSegmentMaxSeconds  int                  `json:"activeSegmentMaxSeconds"`
	AwayWarning              bool                 `json:"awayWarning"`
	ElapsedSeconds           int                  `json:"elapsedSeconds"`
	Paused                   bool                 `json:"paused"`
	DeadlineAt               *time.Time           `json:"deadlineAt,omitempty"`
	RemainingSeconds         *int                 `json:"remainingSeconds,omitempty"`
	ConstraintID             string               `json:"-"`
	ConstraintRevealedAt     *time.Time           `json:"-"`
	ConstraintAcknowledgedAt *time.Time           `json:"-"`
	RevealedConstraint       *RevealedConstraint  `json:"revealedConstraint,omitempty"`
	RequirementExamples      *RequirementExamples `json:"requirementExamples,omitempty"`
	ShownHints               map[Stage][]HintSpec `json:"shownHints"`
	HintCounts               map[Stage]int        `json:"hintCounts"`
	HasMoreHints             map[Stage]bool       `json:"hasMoreHints"`
	LatestTurnSeq            int                  `json:"latestTurnSeq"`
	BoardRevision            int64                `json:"boardRevision"`
	ReportStatus             ReportStatus         `json:"reportStatus"`
	CreatedAt                time.Time            `json:"createdAt"`
	UpdatedAt                time.Time            `json:"updatedAt"`
	ExpiresAt                time.Time            `json:"expiresAt"`
}

// ProjectedNode is a safe bounded representation of a board element.
type ProjectedNode struct {
	Alias       string `json:"alias"`
	ElementID   string `json:"elementId"`
	Type        string `json:"type"`
	Label       string `json:"label"`
	ComponentID string `json:"componentId,omitempty"`
}

// ProjectedEdge is a safe bounded representation of a connector between elements.
type ProjectedEdge struct {
	Alias     string `json:"alias"`
	ElementID string `json:"elementId"`
	FromAlias string `json:"fromAlias,omitempty"`
	ToAlias   string `json:"toAlias,omitempty"`
	FromID    string `json:"fromId,omitempty"`
	ToID      string `json:"toId,omitempty"`
	Label     string `json:"label,omitempty"`
}

// BoardGraph holds the bounded projected topology plus explicit omission counts.
type BoardGraph struct {
	Nodes        []ProjectedNode `json:"nodes"`
	Edges        []ProjectedEdge `json:"edges"`
	OmittedNodes int             `json:"omittedNodes"`
	OmittedEdges int             `json:"omittedEdges"`
	ElementCount int             `json:"elementCount"`
}

// Board holds the attempt-owned private native scene snapshot.
type Board struct {
	AttemptID     string          `json:"attemptId"`
	SchemaVersion int             `json:"schemaVersion"`
	BoardRevision int64           `json:"boardRevision"`
	Scene         json.RawMessage `json:"scene"`
	ElementCount  int             `json:"elementCount"`
	UpdatedAt     time.Time       `json:"updatedAt"`
}

// Checkpoint is an immutable snapshot captured when submitting or skipping a stage.
type Checkpoint struct {
	ID            string          `json:"id"`
	AttemptID     string          `json:"attemptId"`
	Stage         Stage           `json:"stage"`
	StageRevision int             `json:"stageRevision"`
	Skipped       bool            `json:"skipped"`
	BoardRevision int64           `json:"boardRevision"`
	SummaryText   string          `json:"summaryText"`
	Graph         BoardGraph      `json:"graph"`
	Scene         json.RawMessage `json:"scene,omitempty"`
	CreatedAt     time.Time       `json:"createdAt"`
}

// FocusRef ties a coaching point or debrief claim to a validated historical board element or checkpoint.
type FocusRef struct {
	CheckpointID string `json:"checkpointId,omitempty"`
	ElementID    string `json:"elementId,omitempty"`
	Alias        string `json:"alias,omitempty"`
	Label        string `json:"label,omitempty"`
	Kind         string `json:"kind"` // "board_element" | "checkpoint" | "transcript"
	Excerpt      string `json:"excerpt,omitempty"`
}

// TurnOutput is the validated structured interviewer response persisted on a completed turn.
type TurnOutput struct {
	Intent           string              `json:"intent"` // "clarification" | "follow_up" | "guided_feedback" | "recap" | "constraint" | "debrief"
	Reply            string              `json:"reply"`
	Strength         string              `json:"strength,omitempty"`
	Gap              string              `json:"gap,omitempty"`
	NextQuestion     string              `json:"nextQuestion,omitempty"`
	FactIDs          []string            `json:"factIds,omitempty"`
	DisclosedFacts   []DisclosedFactView `json:"disclosedFacts,omitempty"`
	EvidenceRefs     []FocusRef          `json:"evidenceRefs,omitempty"`
	ConstraintAdded  *RevealedConstraint `json:"constraintAdded,omitempty"`
	ItemUpdates      []CriterionUpdate   `json:"itemUpdates,omitempty"`
	ReadyToAdvance   bool                `json:"readyToAdvance,omitempty"`
	StageAdvancedTo  Stage               `json:"stageAdvancedTo,omitempty"`
	AutoHintRevealed bool                `json:"autoHintRevealed,omitempty"`
	ReportReady      bool                `json:"reportReady,omitempty"`
	CreditsRemaining *int                `json:"creditsRemaining,omitempty"`
	CreditsLimit     *int                `json:"creditsLimit,omitempty"`
	CreditsResetAt   *time.Time          `json:"creditsResetAt,omitempty"`
}

// DisclosedFactView is the server-rendered canonical wording of a fact.
type DisclosedFactView struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Answer   string `json:"answer"`
}

// Turn represents one attempt-scoped request/response exchange.
type Turn struct {
	ID              string      `json:"id"`
	AttemptID       string      `json:"attemptId"`
	RequestID       string      `json:"requestId"`
	TurnSeq         *int        `json:"turnSeq,omitempty"`
	TurnType        TurnType    `json:"turnType"`
	Stage           Stage       `json:"stage,omitempty"`
	AttemptRevision int64       `json:"attemptRevision"`
	BoardRevision   int64       `json:"boardRevision"`
	CheckpointID    *string     `json:"checkpointId,omitempty"`
	InputText       string      `json:"inputText"`
	Status          TurnStatus  `json:"status"`
	Output          *TurnOutput `json:"output,omitempty"`
	ErrorCode       string      `json:"errorCode,omitempty"`
	CreatedAt       time.Time   `json:"createdAt"`
	UpdatedAt       time.Time   `json:"updatedAt"`
}

// CriterionRating is the server-validated score band for one rubric dimension.
type CriterionRating string

const (
	RatingNotObserved CriterionRating = "not_observed"
	RatingNeedsWork   CriterionRating = "needs_work"
	RatingDeveloping  CriterionRating = "developing"
	RatingMeetsTarget CriterionRating = "meets_target"
	RatingStrong      CriterionRating = "strong"
)

// CriterionScore is one evaluated rubric dimension inside the immutable debrief report.
type CriterionScore struct {
	DimensionID  string          `json:"dimensionId"`
	Title        string          `json:"title"`
	Weight       int             `json:"weight"`
	Rating       CriterionRating `json:"rating"`
	NumericScore *int            `json:"numericScore,omitempty"` // 1-4; omitted when not_observed
	Reason       string          `json:"reason"`
	Alternatives []string        `json:"alternatives,omitempty"`
	EvidenceRefs []FocusRef      `json:"evidenceRefs,omitempty"`
}

// DebriefPoint is a strength, gap, or trade-off backed by explicit evidence pointers.
type DebriefPoint struct {
	Title        string     `json:"title"`
	Detail       string     `json:"detail"`
	EvidenceRefs []FocusRef `json:"evidenceRefs,omitempty"`
}

// NextPracticeTarget recommends one board experiment and/or one follow-up problem.
type NextPracticeTarget struct {
	Kind         string `json:"kind"` // "board_experiment" | "question"
	Title        string `json:"title"`
	Description  string `json:"description"`
	QuestionSlug string `json:"questionSlug,omitempty"`
}

// DebriefReport is the immutable validated coaching report generated from frozen checkpoints.
type DebriefReport struct {
	AttemptID           string               `json:"attemptId"`
	QuestionSlug        string               `json:"questionSlug"`
	QuestionTitle       string               `json:"questionTitle"`
	QuestionVersion     int                  `json:"questionVersion"`
	RubricVersion       int                  `json:"rubricVersion"`
	RequestID           string               `json:"requestId"`
	EvaluatedWeight     int                  `json:"evaluatedWeight"` // 0..100
	TotalWeight         int                  `json:"totalWeight"`     // 100
	AggregateScore      *float64             `json:"aggregateScore,omitempty"`
	AggregateScaleMax   int                  `json:"aggregateScaleMax"`
	Summary             string               `json:"summary"`
	Criteria            []CriterionScore     `json:"criteria"`
	Strengths           []DebriefPoint       `json:"strengths"`
	Gaps                []DebriefPoint       `json:"gaps"`
	TradeOffs           []DebriefPoint       `json:"tradeOffs"`
	NextTargets         []NextPracticeTarget `json:"nextTargets"`
	UnavailableEvidence []string             `json:"unavailableEvidence"`
	CoachingDisclaimer  string               `json:"coachingDisclaimer"`
	InputCheckpointIDs  []string             `json:"inputCheckpointIds"`
	CreatedAt           time.Time            `json:"createdAt"`
}

// RoomState is returned by GET /interview/attempts/{id} for initial load and resume.
type RoomState struct {
	Attempt            Attempt                         `json:"attempt"`
	Question           PublicQuestion                  `json:"question"`
	Board              Board                           `json:"board"`
	Checkpoints        []Checkpoint                    `json:"checkpoints"`
	Turns              []Turn                          `json:"turns"`
	Report             *DebriefReport                  `json:"report,omitempty"`
	LevelPolicy        *LevelPolicy                    `json:"levelPolicy,omitempty"`
	StageCriteria      map[Stage][]StageCriterionState `json:"stageCriteria,omitempty"`
	ClarificationsUsed map[Stage]int                   `json:"clarificationsUsed,omitempty"`
	CheckpointsUsed    map[Stage]int                   `json:"checkpointsUsed,omitempty"`
	AIEnabled          bool                            `json:"aiEnabled"`
	ServerNow          time.Time                       `json:"serverNow"`
}

// ActionRequest is sent to POST /interview/attempts/{id}/actions.
type ActionRequest struct {
	Action            ActionType `json:"action"`
	ExpectedRevision  int64      `json:"expectedRevision"`
	ExpectedHintCount *int       `json:"expectedHintCount,omitempty"`
	Stage             Stage      `json:"stage,omitempty"`
}

// CandidateLevelOption backs backend-owned target interview level options shown at attempt start.
type CandidateLevelOption struct {
	Value           string `json:"value"`
	Label           string `json:"label"`
	ExperienceRange string `json:"experienceRange"`
	Description     string `json:"description"`
	Pacing          string `json:"pacing"`
}

// TaxonomyOption backs backend-owned filter dropdowns and labels.
type TaxonomyOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// DurationOption backs backend-owned duration filter presets.
type DurationOption struct {
	Minutes int    `json:"minutes"`
	Label   string `json:"label"`
}

// StageFlowItem backs the backend-owned 5-stage session timeline rail.
type StageFlowItem struct {
	Index  string `json:"index"`
	ID     Stage  `json:"id"`
	Label  string `json:"label"`
	Detail string `json:"detail"`
	Accent bool   `json:"accent,omitempty"`
}

// PolicyInfo exposes authoritative retention, credit, and concurrency policies to the UI.
type PolicyInfo struct {
	IncompleteRetentionDays int  `json:"incompleteRetentionDays"`
	CompletedRetentionDays  int  `json:"completedRetentionDays"`
	CreditsPerTurn          int  `json:"creditsPerTurn"`
	MaxActiveAttempts       int  `json:"maxActiveAttempts"`
	HintsFree               bool `json:"hintsFree"`
	AwayWarningHours        int  `json:"awayWarningHours"`
}

// UserProgressSummary rolls up user stats across the entire question bank.
type UserProgressSummary struct {
	LiveCount            int `json:"liveCount"`
	UpcomingCount        int `json:"upcomingCount"`
	AttemptedCount       int `json:"attemptedCount"`
	ActiveCount          int `json:"activeCount"`
	CompletedCount       int `json:"completedCount"`
	TotalPracticeSeconds int `json:"totalPracticeSeconds"`
	BookmarkedCount      int `json:"bookmarkedCount"`
}

// CatalogResponse is returned by GET /interview/catalog.
type CatalogResponse struct {
	InterviewEnabled    bool                   `json:"interviewEnabled"`
	ModesAvailable      []Mode                 `json:"modesAvailable"`
	Levels              []CandidateLevelOption `json:"levels"`
	Topics              []TaxonomyOption       `json:"topics"`
	Difficulties        []TaxonomyOption       `json:"difficulties"`
	DurationOptions     []DurationOption       `json:"durationOptions"`
	StageFlow           []StageFlowItem        `json:"stageFlow"`
	Policy              PolicyInfo             `json:"policy"`
	UserProgressSummary UserProgressSummary    `json:"userProgressSummary"`
	ServerNow           time.Time              `json:"serverNow"`
}

// DifficultyBreakdown tracks completed vs total live questions for one level.
type DifficultyBreakdown struct {
	Difficulty Difficulty `json:"difficulty"`
	Completed  int        `json:"completed"`
	InProgress int        `json:"inProgress"`
	Total      int        `json:"total"`
}

// UserProgressDashboard is returned by GET /interview/progress.
type UserProgressDashboard struct {
	Summary       UserProgressSummary   `json:"summary"`
	ByDifficulty  []DifficultyBreakdown `json:"byDifficulty"`
	Active        []AttemptSummary      `json:"active"`
	RecentUpdated []AttemptSummary      `json:"recent"`
	ServerNow     time.Time             `json:"serverNow"`
}

// PageInfo describes cursor pagination metadata.
type PageInfo struct {
	HasMore    bool   `json:"hasMore"`
	NextCursor string `json:"nextCursor,omitempty"`
	Total      int    `json:"total"`
}

// TurnRequest is sent to POST /interview/attempts/{id}/turns/stream.
type TurnRequest struct {
	RequestID       string   `json:"requestId"`
	TurnType        TurnType `json:"turnType"`
	AttemptRevision int64    `json:"attemptRevision"`
	BoardRevision   int64    `json:"boardRevision"`
	Stage           Stage    `json:"stage,omitempty"`
	Text            string   `json:"text"`
}

// StreamEvent is emitted as SSE frames on POST /interview/attempts/{id}/turns/stream.
type StreamEvent struct {
	Event            string              `json:"-"`
	RequestID        string              `json:"requestId"`
	Sequence         int                 `json:"sequence"`
	AttemptRevision  int64               `json:"attemptRevision,omitempty"`
	BoardRevision    int64               `json:"boardRevision,omitempty"`
	Status           string              `json:"status,omitempty"`
	Message          string              `json:"message,omitempty"`
	ErrorCode        string              `json:"code,omitempty"`
	Turn             *Turn               `json:"turn,omitempty"`
	Attempt          *Attempt            `json:"attempt,omitempty"`
	Checkpoint       *Checkpoint         `json:"checkpoint,omitempty"`
	Report           *DebriefReport      `json:"report,omitempty"`
	ConstraintAdded  *RevealedConstraint `json:"constraintAdded,omitempty"`
	CreditsRemaining *int                `json:"creditsRemaining,omitempty"`
	CreditsLimit     *int                `json:"creditsLimit,omitempty"`
	CreditsResetAt   *time.Time          `json:"creditsResetAt,omitempty"`
}

// ToolTelemetry captures bounded non-PII metrics for logs.
type ToolTelemetry struct {
	Rounds       int
	ReadCalls    int
	PromptTokens int
	OutputTokens int
	OutcomeCode  string
}
