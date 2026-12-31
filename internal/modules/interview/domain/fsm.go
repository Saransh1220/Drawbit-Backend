package domain

import (
	"slices"
	"time"
)

func IsValidStage(s Stage) bool {
	for _, candidate := range StageOrder {
		if candidate == s {
			return true
		}
	}
	return false
}

func StageIndex(s Stage) int {
	for i, candidate := range StageOrder {
		if candidate == s {
			return i
		}
	}
	return -1
}

func NextStage(s Stage) (Stage, bool) {
	idx := StageIndex(s)
	if idx < 0 || idx+1 >= len(StageOrder) {
		return "", false
	}
	return StageOrder[idx+1], true
}

func PreviousStage(s Stage) (Stage, bool) {
	idx := StageIndex(s)
	if idx <= 0 {
		return "", false
	}
	return StageOrder[idx-1], true
}

// ComputeElapsedSeconds computes server-owned active time for guided sessions.
func ComputeElapsedSeconds(a Attempt, now time.Time) int {
	elapsed := a.ActiveSeconds
	if elapsed < 0 {
		elapsed = 0
	}
	if a.Status == StatusActive && !a.Paused && a.ActiveSince != nil && now.After(*a.ActiveSince) {
		elapsed += int(now.Sub(*a.ActiveSince).Seconds())
	}
	return elapsed
}

// ComputeRemainingSeconds derives remaining time from a fixed server deadline for mock sessions.
func ComputeRemainingSeconds(a Attempt, now time.Time) *int {
	if a.Mode != ModeMock || a.DeadlineAt == nil {
		return nil
	}
	rem := int(a.DeadlineAt.Sub(now).Seconds())
	if rem < 0 {
		rem = 0
	}
	return &rem
}

// ShouldRevealConstraint enforces deterministic constraint reveal exactly once
// after a submitted (non-skipped) HLD baseline checkpoint, before deep dive.
func ShouldRevealConstraint(a Attempt, checkpointStage Stage, skipped bool) bool {
	if a.Status != StatusActive || skipped {
		return false
	}
	if a.ConstraintID == "" || a.ConstraintRevealedAt != nil {
		return false
	}
	return checkpointStage == StageHighLevelDesign
}

// HasSkippedStage reports whether a stage is currently marked skipped.
func HasSkippedStage(skipped []Stage, stage Stage) bool {
	for _, s := range skipped {
		if s == stage {
			return true
		}
	}
	return false
}

// AddSkippedStage appends a stage without duplicates.
func AddSkippedStage(skipped []Stage, stage Stage) []Stage {
	if HasSkippedStage(skipped, stage) {
		return append([]Stage(nil), skipped...)
	}
	out := make([]Stage, len(skipped)+1)
	copy(out, skipped)
	out[len(skipped)] = stage
	return out
}

// RemoveSkippedStage clears a stage from skipped when the candidate submits real evidence later.
func RemoveSkippedStage(skipped []Stage, stage Stage) []Stage {
	out := make([]Stage, 0, len(skipped))
	for _, s := range skipped {
		if s != stage {
			out = append(out, s)
		}
	}
	return out
}

// AddCompletedStage appends a non-skipped submitted checkpoint stage without duplicates.
func AddCompletedStage(completed []Stage, stage Stage) []Stage {
	for _, s := range completed {
		if s == stage {
			return append([]Stage(nil), completed...)
		}
	}
	out := make([]Stage, len(completed)+1)
	copy(out, completed)
	out[len(completed)] = stage
	return out
}

// ValidateAction verifies legal transitions for non-AI attempt actions.
func ValidateAction(a Attempt, action ActionType) error {
	switch action {
	case ActionPause:
		if a.Status != StatusActive {
			return ErrInvalidTransition("Only an active interview can be paused.")
		}
		if a.Mode != ModeGuided {
			return ErrInvalidTransition("Timed mock interviews cannot be paused.")
		}
		if a.Paused {
			return nil
		}
		return nil
	case ActionResume:
		if a.Status != StatusActive {
			return ErrInvalidTransition("Only an active interview can be resumed.")
		}
		return nil
	case ActionAcknowledgeConstraint:
		if a.ConstraintRevealedAt == nil {
			return ErrInvalidTransition("No constraint has been revealed yet.")
		}
		return nil
	case ActionShowHint:
		if a.Status != StatusActive || a.Mode != ModeGuided {
			return ErrInvalidTransition("Hints are only available during active Guided Practice.")
		}
		return nil
	case ActionAdvanceStage:
		if a.Status != StatusActive {
			return ErrInvalidTransition("Cannot advance stage when the interview is not active.")
		}
		if _, ok := NextStage(a.Stage); !ok {
			return ErrInvalidTransition("You are already on the final stage.")
		}
		if a.Mode == ModeGuided && !slices.Contains(a.CompletedStages, a.Stage) {
			return ErrInvalidTransition("Submit an answer or explicitly skip this stage.")
		}
		return nil
	case ActionSkipStage:
		if a.Status != StatusActive {
			return ErrInvalidTransition("Cannot skip stage when the interview is not active.")
		}
		if a.Stage == StageWrapDebrief {
			return ErrInvalidTransition("The wrap stage cannot be skipped; use Finish to complete the interview.")
		}
		return nil
	case ActionReturnPreviousStage:
		if a.Status != StatusActive || a.Mode != ModeGuided {
			return ErrInvalidTransition("Returning to a previous stage is only available in active Guided Practice.")
		}
		if _, ok := PreviousStage(a.Stage); !ok {
			return ErrInvalidTransition("You are already on the first stage.")
		}
		return nil
	case ActionFinish:
		if a.Status == StatusCompleted {
			return ErrInvalidTransition("This interview is already completed.")
		}
		return nil
	case ActionHeartbeat:
		if a.Status != StatusActive {
			return nil
		}
		return nil
	default:
		return ErrInvalidRequest("Unsupported interview action.")
	}
}

// ValidateTurnAllowed verifies whether a turn command is legal for the current attempt lifecycle.
func ValidateTurnAllowed(a Attempt, turnType TurnType) error {
	switch turnType {
	case TurnClarification, TurnFollowUp, TurnCheckpoint:
		if a.Status != StatusActive {
			return ErrInvalidTransition("This interview is no longer accepting new turns.")
		}
		return nil
	case TurnDebrief:
		if a.Status == StatusCompleted && a.ReportStatus == ReportReady {
			return ErrInvalidTransition("This interview already has an accepted debrief report.")
		}
		if a.Status != StatusFinalizing {
			return ErrInvalidTransition("Finish the interview before generating its debrief report.")
		}
		return nil
	default:
		return ErrInvalidRequest("Unsupported turn type.")
	}
}

// PopulateAttemptViews fills derived public fields (elapsed time, revealed constraint, hint availability, away warning).
func PopulateAttemptViews(a *Attempt, q QuestionManifest, now time.Time) {
	a.ElapsedSeconds = ComputeElapsedSeconds(*a, now)
	a.RemainingSeconds = ComputeRemainingSeconds(*a, now)
	if a.TimerMode == "" {
		if a.Mode == ModeMock {
			a.TimerMode = "countdown"
		} else {
			a.TimerMode = "stopwatch"
		}
	}
	if a.ActiveSegmentMaxSeconds <= 0 {
		a.ActiveSegmentMaxSeconds = DefaultMaxActiveSegmentSecs
	}
	if a.CompletedStages == nil {
		a.CompletedStages = []Stage{}
	}
	if a.SkippedStages == nil {
		a.SkippedStages = []Stage{}
	}
	if a.ShownHints == nil {
		a.ShownHints = map[Stage][]HintSpec{}
	}
	hintCounts := q.ComputeHintCounts()
	a.HintCounts = hintCounts
	hasMore := make(map[Stage]bool, len(StageOrder))
	for _, st := range StageOrder {
		total := hintCounts[st]
		shown := len(a.ShownHints[st])
		hasMore[st] = total > shown
	}
	a.HasMoreHints = hasMore
	if a.Status == StatusActive && !a.Paused && a.Mode == ModeGuided && a.ActiveSince != nil {
		anchor := *a.ActiveSince
		if a.LastHeartbeatAt != nil && a.LastHeartbeatAt.After(anchor) {
			anchor = *a.LastHeartbeatAt
		}
		if now.Sub(anchor) >= time.Duration(a.ActiveSegmentMaxSeconds)*time.Second {
			a.AwayWarning = true
		}
	}
	if a.ConstraintRevealedAt != nil && a.ConstraintID != "" {
		if cv, ok := q.FindConstraint(a.ConstraintID); ok {
			a.RevealedConstraint = &RevealedConstraint{
				ID:             cv.ID,
				Title:          cv.Title,
				DisplayText:    cv.DisplayText,
				RevealedAt:     a.ConstraintRevealedAt.UTC(),
				AcknowledgedAt: a.ConstraintAcknowledgedAt,
			}
		}
	}
}
