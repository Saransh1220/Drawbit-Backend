package content

import (
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/drawbit/backend/internal/modules/interview/domain"
)

//go:embed policies/levels.json policies/stage_criteria.json
var embeddedPolicies embed.FS

// PolicyBundle holds validated level policies and structured stage criteria loaded from JSON.
type PolicyBundle struct {
	Levels        []domain.LevelPolicy
	LevelsByID    map[domain.CandidateLevel]domain.LevelPolicy
	StageCriteria map[string]map[domain.Stage][]domain.StageCriterion
}

// LoadPolicies parses and validates policies/levels.json and policies/stage_criteria.json against cat.
func LoadPolicies(cat *Catalog) (*PolicyBundle, error) {
	rawLevels, err := embeddedPolicies.ReadFile("policies/levels.json")
	if err != nil {
		return nil, fmt.Errorf("read policies/levels.json: %w", err)
	}
	var levels []domain.LevelPolicy
	if err := json.Unmarshal(rawLevels, &levels); err != nil {
		return nil, fmt.Errorf("parse policies/levels.json: %w", err)
	}
	if len(levels) != 3 {
		return nil, fmt.Errorf("expected 3 level policies, got %d", len(levels))
	}
	byID := make(map[domain.CandidateLevel]domain.LevelPolicy, len(levels))
	for _, lp := range levels {
		if !domain.IsValidCandidateLevel(lp.Level) {
			return nil, fmt.Errorf("invalid level policy key %q", lp.Level)
		}
		if _, dup := byID[lp.Level]; dup {
			return nil, fmt.Errorf("duplicate level policy %q", lp.Level)
		}
		if strings.TrimSpace(lp.Label) == "" || strings.TrimSpace(lp.ExperienceRange) == "" || strings.TrimSpace(lp.Description) == "" || strings.TrimSpace(lp.PacingSummary) == "" {
			return nil, fmt.Errorf("level policy %q missing required UI metadata", lp.Level)
		}
		if strings.TrimSpace(lp.Expectations.Focus) == "" || strings.TrimSpace(lp.Expectations.FollowUpStyle) == "" || strings.TrimSpace(lp.Expectations.DebriefBar) == "" {
			return nil, fmt.Errorf("level policy %q missing required expectations", lp.Level)
		}
		for _, st := range domain.StageOrder {
			sp, ok := lp.StagePolicies[st]
			if !ok {
				return nil, fmt.Errorf("level policy %q missing stagePolicy for %s", lp.Level, st)
			}
			if sp.MaxClarifications < 0 || sp.MaxCheckpoints < 1 || sp.TargetMinutes < 1 {
				return nil, fmt.Errorf("level policy %q stage %s has invalid limits", lp.Level, st)
			}
			if m, ok := lp.RubricMultipliers[st]; !ok || m <= 0 {
				return nil, fmt.Errorf("level policy %q stage %s missing positive rubricMultiplier", lp.Level, st)
			}
		}
		byID[lp.Level] = lp
	}
	sort.Slice(levels, func(i, j int) bool {
		return levels[i].SortOrder < levels[j].SortOrder
	})

	rawCriteria, err := embeddedPolicies.ReadFile("policies/stage_criteria.json")
	if err != nil {
		return nil, fmt.Errorf("read policies/stage_criteria.json: %w", err)
	}
	var criteria map[string]map[domain.Stage][]domain.StageCriterion
	if err := json.Unmarshal(rawCriteria, &criteria); err != nil {
		return nil, fmt.Errorf("parse policies/stage_criteria.json: %w", err)
	}

	if cat != nil {
		for _, q := range cat.All() {
			byStage, ok := criteria[q.Slug]
			if !ok {
				return nil, fmt.Errorf("stage_criteria.json missing question %q", q.Slug)
			}
			dimIDs := make(map[string]bool, len(q.Rubric))
			for _, d := range q.Rubric {
				dimIDs[d.ID] = true
			}
			for _, st := range domain.StageOrder {
				items := byStage[st]
				if len(items) == 0 {
					return nil, fmt.Errorf("stage_criteria.json %s.%s must have at least one criterion", q.Slug, st)
				}
				seen := make(map[string]bool, len(items))
				hasJunior := false
				for _, it := range items {
					if strings.TrimSpace(it.ID) == "" || len(it.ID) > 64 || seen[it.ID] {
						return nil, fmt.Errorf("invalid or duplicate criterion id %q in %s.%s", it.ID, q.Slug, st)
					}
					if !domain.IsValidCandidateLevel(it.MinLevel) {
						return nil, fmt.Errorf("invalid minLevel %q in %s.%s.%s", it.MinLevel, q.Slug, st, it.ID)
					}
					if _, safe := domain.ValidateTextSafe(it.Text, 300); !safe || strings.TrimSpace(it.Text) == "" {
						return nil, fmt.Errorf("invalid or unsafe text in %s.%s.%s", q.Slug, st, it.ID)
					}
					if it.RubricDimensionID != "" && !dimIDs[it.RubricDimensionID] {
						return nil, fmt.Errorf("unknown rubricDimensionId %q in %s.%s.%s", it.RubricDimensionID, q.Slug, st, it.ID)
					}
					if it.MinLevel == domain.LevelJunior {
						hasJunior = true
					}
					seen[it.ID] = true
				}
				if !hasJunior {
					return nil, fmt.Errorf("%s.%s must have at least one junior-level criterion", q.Slug, st)
				}
			}
		}
	}

	return &PolicyBundle{
		Levels:        levels,
		LevelsByID:    byID,
		StageCriteria: criteria,
	}, nil
}

// LevelOptions converts loaded level policies to catalog API options without duplicating literals.
func (b *PolicyBundle) LevelOptions() []domain.CandidateLevelOption {
	if b == nil {
		return nil
	}
	out := make([]domain.CandidateLevelOption, 0, len(b.Levels))
	for _, lp := range b.Levels {
		out = append(out, lp.ToOption())
	}
	return out
}

func (b *PolicyBundle) PolicyFor(level domain.CandidateLevel) domain.LevelPolicy {
	if b != nil {
		if lp, ok := b.LevelsByID[level]; ok {
			return lp
		}
		if lp, ok := b.LevelsByID[domain.LevelMid]; ok {
			return lp
		}
	}
	return domain.LevelPolicy{Level: domain.LevelMid}
}

func (b *PolicyBundle) CriteriaFor(slug string, stage domain.Stage) []domain.StageCriterion {
	if b == nil {
		return nil
	}
	byStage := b.StageCriteria[slug]
	if byStage == nil {
		return nil
	}
	return byStage[stage]
}
