package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"sort"
)

type CriterionStatus string

const (
	CriterionCovered CriterionStatus = "covered"
	CriterionMissing CriterionStatus = "missing"
)

// StagePolicy holds backend-configurable caps and soft time targets for one stage at one level.
type StagePolicy struct {
	MaxClarifications int `json:"maxClarifications"`
	MaxCheckpoints    int `json:"maxCheckpoints"`
	TargetMinutes     int `json:"targetMinutes"`
}

// LevelExpectations carries structured coaching and grading expectations injected into AI context JSON.
type LevelExpectations struct {
	Focus         string `json:"focus"`
	FollowUpStyle string `json:"followUpStyle"`
	DebriefBar    string `json:"debriefBar"`
}

// LevelPolicy is the single DB-backed policy record governing pacing, depth, hints, and rubric emphasis.
type LevelPolicy struct {
	Level                CandidateLevel        `json:"level"`
	SortOrder            int                   `json:"sortOrder"`
	Label                string                `json:"label"`
	ExperienceRange      string                `json:"experienceRange"`
	Description          string                `json:"description"`
	PacingSummary        string                `json:"pacingSummary"`
	Expectations         LevelExpectations     `json:"expectations"`
	StagePolicies        map[Stage]StagePolicy `json:"stagePolicies"`
	RubricMultipliers    map[Stage]float64     `json:"rubricMultipliers"`
	AutoHintOnMiss       bool                  `json:"autoHintOnMiss"`
	AutoHintOnConstraint bool                  `json:"autoHintOnConstraint"`
	ConstraintFraming    string                `json:"constraintFraming"`
}

func (p LevelPolicy) Checksum() string {
	raw, _ := json.Marshal(p)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (p LevelPolicy) ToOption() CandidateLevelOption {
	return CandidateLevelOption{
		Value:           string(p.Level),
		Label:           p.Label,
		ExperienceRange: p.ExperienceRange,
		Description:     p.Description,
		Pacing:          p.PacingSummary,
	}
}

func (p LevelPolicy) StagePolicyFor(stage Stage) StagePolicy {
	if sp, ok := p.StagePolicies[stage]; ok {
		return sp
	}
	return StagePolicy{MaxClarifications: 2, MaxCheckpoints: 1, TargetMinutes: 5}
}

// StageCriterion defines one structured, DB-backed check item for a question stage.
type StageCriterion struct {
	ID                string         `json:"id"`
	SortOrder         int            `json:"sortOrder"`
	MinLevel          CandidateLevel `json:"minLevel"`
	Text              string         `json:"text"`
	RubricDimensionID string         `json:"rubricDimensionId"`
}

// CriterionUpdate is a single structured item evaluation emitted by the interviewer tool.
type CriterionUpdate struct {
	ID     string          `json:"id"`
	Status CriterionStatus `json:"status"`
}

// StageCriterionState is the public room projection of one active criterion and its status.
type StageCriterionState struct {
	ID       string          `json:"id"`
	Text     string          `json:"text"`
	MinLevel CandidateLevel  `json:"minLevel"`
	Status   CriterionStatus `json:"status"`
}

// StageCoverage stores persisted coverage state keyed by stageId -> criterionId -> status.
type StageCoverage map[Stage]map[string]CriterionStatus

func CandidateLevelRank(l CandidateLevel) int {
	switch l {
	case LevelJunior:
		return 1
	case LevelSenior:
		return 3
	default:
		return 2
	}
}

func FilterCriteriaForLevel(items []StageCriterion, level CandidateLevel) []StageCriterion {
	target := CandidateLevelRank(level)
	out := make([]StageCriterion, 0, len(items))
	for _, it := range items {
		if CandidateLevelRank(it.MinLevel) <= target {
			out = append(out, it)
		}
	}
	return out
}

func CloneStageCoverage(src StageCoverage) StageCoverage {
	out := make(StageCoverage, len(src))
	for st, m := range src {
		inner := make(map[string]CriterionStatus, len(m))
		for k, v := range m {
			inner[k] = v
		}
		out[st] = inner
	}
	return out
}

// NormalizeRubricWeights scales authored rubric weights using stage multipliers so the result sums strictly to 100.
func NormalizeRubricWeights(rubric []RubricDimension, multipliers map[Stage]float64) []int {
	n := len(rubric)
	if n == 0 {
		return nil
	}
	raw := make([]float64, n)
	sum := 0.0
	for i, dim := range rubric {
		mult := 1.0
		if len(dim.Stages) > 0 && len(multipliers) > 0 {
			mSum := 0.0
			mCount := 0
			for _, st := range dim.Stages {
				if m, ok := multipliers[st]; ok && m > 0 {
					mSum += m
					mCount++
				}
			}
			if mCount > 0 {
				mult = mSum / float64(mCount)
			}
		}
		raw[i] = float64(dim.Weight) * mult
		sum += raw[i]
	}
	if sum <= 0 {
		out := make([]int, n)
		for i, dim := range rubric {
			out[i] = dim.Weight
		}
		return out
	}

	type rem struct {
		idx  int
		frac float64
	}
	out := make([]int, n)
	rems := make([]rem, n)
	used := 0
	for i := range raw {
		scaled := (raw[i] / sum) * 100.0
		floor := int(math.Floor(scaled))
		if floor < 1 {
			floor = 1
		}
		out[i] = floor
		used += floor
		rems[i] = rem{idx: i, frac: scaled - math.Floor(scaled)}
	}
	if used < 100 {
		sort.Slice(rems, func(i, j int) bool {
			if rems[i].frac == rems[j].frac {
				return rems[i].idx < rems[j].idx
			}
			return rems[i].frac > rems[j].frac
		})
		for i := 0; used < 100; i++ {
			out[rems[i%n].idx]++
			used++
		}
	} else if used > 100 {
		sort.Slice(rems, func(i, j int) bool {
			if rems[i].frac == rems[j].frac {
				return rems[i].idx > rems[j].idx
			}
			return rems[i].frac < rems[j].frac
		})
		for i := 0; used > 100; i++ {
			idx := rems[i%n].idx
			if out[idx] > 1 {
				out[idx]--
				used--
			}
		}
	}
	return out
}
