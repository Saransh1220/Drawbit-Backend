package content

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/drawbit/backend/internal/modules/interview/domain"
)

//go:embed questions/*.json
var embeddedQuestions embed.FS

// Catalog holds validated, versioned question manifests indexed by (slug, version).
type Catalog struct {
	bySlugVersion map[string]domain.QuestionManifest
	latestBySlug  map[string]domain.QuestionManifest
	slugs         []string
}

func keyFor(slug string, version int) string {
	return fmt.Sprintf("%s@%d", slug, version)
}

// LoadEmbedded parses and validates every question manifest compiled into the backend.
func LoadEmbedded() (*Catalog, error) {
	return LoadFromFS(embeddedQuestions, "questions")
}

// LoadFromFS parses and validates all *.json question manifests inside dir.
func LoadFromFS(fsys fs.FS, dir string) (*Catalog, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read interview catalog directory %q: %w", dir, err)
	}
	manifests := make([]domain.QuestionManifest, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := fs.ReadFile(fsys, dir+"/"+entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read question file %q: %w", entry.Name(), err)
		}
		var q domain.QuestionManifest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, fmt.Errorf("parse question file %q: %w", entry.Name(), err)
		}
		manifests = append(manifests, q)
	}
	return NewCatalog(manifests)
}

// NewCatalog validates all supplied manifests and builds an immutable catalog projection.
func NewCatalog(manifests []domain.QuestionManifest) (*Catalog, error) {
	c := &Catalog{
		bySlugVersion: make(map[string]domain.QuestionManifest, len(manifests)),
		latestBySlug:  make(map[string]domain.QuestionManifest, len(manifests)),
	}
	for _, q := range manifests {
		if err := ValidateManifest(q); err != nil {
			return nil, fmt.Errorf("question %q v%d invalid: %w", q.Slug, q.Version, err)
		}
		k := keyFor(q.Slug, q.Version)
		if _, dup := c.bySlugVersion[k]; dup {
			return nil, fmt.Errorf("duplicate question %s", k)
		}
		c.bySlugVersion[k] = q
		if prev, exists := c.latestBySlug[q.Slug]; !exists || q.Version > prev.Version {
			if q.EffectiveLifecycleStatus() == domain.LifecyclePublished {
				c.latestBySlug[q.Slug] = q
			}
		}
	}
	for slug := range c.latestBySlug {
		c.slugs = append(c.slugs, slug)
	}
	sort.Slice(c.slugs, func(i, j int) bool {
		a := c.latestBySlug[c.slugs[i]]
		b := c.latestBySlug[c.slugs[j]]
		if a.SortOrder != b.SortOrder {
			return a.SortOrder < b.SortOrder
		}
		return a.Slug < b.Slug
	})
	return c, nil
}

// All returns every validated manifest version sorted deterministically by (sortOrder, slug, version).
func (c *Catalog) All() []domain.QuestionManifest {
	out := make([]domain.QuestionManifest, 0, len(c.bySlugVersion))
	for _, q := range c.bySlugVersion {
		out = append(out, q)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder < out[j].SortOrder
		}
		if out[i].Slug != out[j].Slug {
			return out[i].Slug < out[j].Slug
		}
		return out[i].Version < out[j].Version
	})
	return out
}

// ContentChecksum returns a deterministic SHA-256 hex digest of a manifest for idempotent DB seeding.
func ContentChecksum(q domain.QuestionManifest) string {
	return q.Checksum()
}

// Topics returns the canonical filter taxonomy owned by the backend.
func Topics() []domain.TaxonomyOption {
	return []domain.TaxonomyOption{
		{Value: string(domain.TopicFundamentals), Label: "Fundamentals"},
		{Value: string(domain.TopicAsync), Label: "Asynchronous work"},
		{Value: string(domain.TopicStorage), Label: "Storage"},
		{Value: string(domain.TopicRealtime), Label: "Real-time"},
		{Value: string(domain.TopicReliability), Label: "Reliability"},
	}
}

// Difficulties returns the canonical difficulty filter options owned by the backend.
func Difficulties() []domain.TaxonomyOption {
	return []domain.TaxonomyOption{
		{Value: string(domain.DifficultyFoundations), Label: "Foundations"},
		{Value: string(domain.DifficultyIntermediate), Label: "Intermediate"},
		{Value: string(domain.DifficultyAdvanced), Label: "Advanced"},
	}
}

// CandidateLevels returns the canonical experience-level options loaded from policies/levels.json.
func CandidateLevels() []domain.CandidateLevelOption {
	bundle, err := LoadPolicies(nil)
	if err != nil {
		return nil
	}
	return bundle.LevelOptions()
}

// DurationOptions returns canonical duration filter presets owned by the backend.
func DurationOptions() []domain.DurationOption {
	return []domain.DurationOption{
		{Minutes: 30, Label: "Up to 30 min"},
		{Minutes: 45, Label: "Up to 45 min"},
		{Minutes: 60, Label: "Up to 60 min"},
	}
}

// StageFlow returns the canonical 5-stage guided interview timeline shown in the UI rail.
func StageFlow() []domain.StageFlowItem {
	return []domain.StageFlowItem{
		{Index: "01", ID: domain.StageBriefClarify, Label: "Requirements", Detail: "List the main features and the limits they must meet."},
		{Index: "02", ID: domain.StageInterfacesData, Label: "Interfaces & data", Detail: "Define key operations, entities, and volume."},
		{Index: "03", ID: domain.StageHighLevelDesign, Label: "High-level design", Detail: "Sketch the happy path on your private Drawbit board."},
		{Index: "04", ID: domain.StageDeepDive, Label: "Constraint twist", Detail: "One real failure arrives mid-session. Adapt and explain.", Accent: true},
		{Index: "05", ID: domain.StageWrapDebrief, Label: "Evidence debrief", Detail: "Review strengths, gaps, and checkpoints linked to your board."},
	}
}

// ValidateManifest enforces structural, stage, disclosure, constraint, and rubric invariants.
func ValidateManifest(q domain.QuestionManifest) error {
	if strings.TrimSpace(q.Slug) == "" || strings.ContainsAny(q.Slug, " \t\n/") {
		return fmt.Errorf("invalid slug")
	}
	if q.Version < 1 || q.PolicyVersion < 1 || q.RubricVersion < 1 {
		return fmt.Errorf("versions must be positive integers")
	}
	if strings.TrimSpace(q.Title) == "" || strings.TrimSpace(q.Brief) == "" || strings.TrimSpace(q.Summary) == "" {
		return fmt.Errorf("title, summary, and brief are required")
	}
	switch q.Difficulty {
	case domain.DifficultyFoundations, domain.DifficultyIntermediate, domain.DifficultyAdvanced:
	default:
		return fmt.Errorf("invalid difficulty %q", q.Difficulty)
	}
	if q.EstimatedMinutes < 10 || q.EstimatedMinutes > 120 {
		return fmt.Errorf("estimatedMinutes out of range")
	}
	if len(q.Topics) == 0 {
		return fmt.Errorf("at least one topic is required")
	}
	for _, t := range q.Topics {
		switch t {
		case domain.TopicFundamentals, domain.TopicAsync, domain.TopicStorage, domain.TopicRealtime, domain.TopicReliability:
		default:
			return fmt.Errorf("invalid topic %q", t)
		}
	}
	if len(q.Stages) != len(domain.StageOrder) {
		return fmt.Errorf("expected %d ordered stages, got %d", len(domain.StageOrder), len(q.Stages))
	}
	for i, st := range q.Stages {
		if st.ID != domain.StageOrder[i] {
			return fmt.Errorf("stage %d must be %s, got %s", i, domain.StageOrder[i], st.ID)
		}
		if strings.TrimSpace(st.Title) == "" || strings.TrimSpace(st.Goal) == "" || strings.TrimSpace(st.Prompt) == "" {
			return fmt.Errorf("stage %s requires title, goal, and prompt", st.ID)
		}
		for _, item := range st.Checklist {
			if _, ok := domain.ValidateTextSafe(item, 300); !ok {
				return fmt.Errorf("stage %s checklist item invalid or unsafe", st.ID)
			}
		}
		for _, item := range st.StarterQuestions {
			if _, ok := domain.ValidateTextSafe(item, 300); !ok {
				return fmt.Errorf("stage %s starter question invalid or unsafe", st.ID)
			}
		}
		if st.ExampleFormat != nil {
			if _, ok := domain.ValidateTextSafe(st.ExampleFormat.Label, 120); !ok {
				return fmt.Errorf("stage %s exampleFormat label invalid or unsafe", st.ID)
			}
			for _, line := range st.ExampleFormat.Lines {
				if _, ok := domain.ValidateTextSafe(line, 300); !ok {
					return fmt.Errorf("stage %s exampleFormat line invalid or unsafe", st.ID)
				}
			}
		}
		if st.Tip != "" {
			if _, ok := domain.ValidateTextSafe(st.Tip, 300); !ok {
				return fmt.Errorf("stage %s tip invalid or unsafe", st.ID)
			}
		}
	}
	factIDs := make(map[string]bool, len(q.Facts))
	for _, f := range q.Facts {
		if strings.TrimSpace(f.ID) == "" || factIDs[f.ID] {
			return fmt.Errorf("duplicate or empty fact id %q", f.ID)
		}
		if !domain.IsValidStage(f.RelatedStage) {
			return fmt.Errorf("fact %q references invalid stage %q", f.ID, f.RelatedStage)
		}
		switch f.DisclosurePolicy {
		case "on_request", "open_choice", "out_of_scope":
		default:
			return fmt.Errorf("fact %q has invalid disclosurePolicy %q", f.ID, f.DisclosurePolicy)
		}
		if strings.TrimSpace(f.CanonicalAnswer) == "" {
			return fmt.Errorf("fact %q missing canonicalAnswer", f.ID)
		}
		factIDs[f.ID] = true
	}
	if len(q.Constraints) == 0 {
		return fmt.Errorf("at least one constraint variant is required")
	}
	constraintIDs := make(map[string]bool, len(q.Constraints))
	for _, cv := range q.Constraints {
		if strings.TrimSpace(cv.ID) == "" || constraintIDs[cv.ID] {
			return fmt.Errorf("duplicate or empty constraint id %q", cv.ID)
		}
		if cv.EligibleAfterStage != domain.StageHighLevelDesign {
			return fmt.Errorf("constraint %q must reveal after high_level_design, got %q", cv.ID, cv.EligibleAfterStage)
		}
		if strings.TrimSpace(cv.Title) == "" || strings.TrimSpace(cv.DisplayText) == "" || strings.TrimSpace(cv.ExpectedReasoning) == "" {
			return fmt.Errorf("constraint %q missing required text", cv.ID)
		}
		constraintIDs[cv.ID] = true
	}
	hintIDs := make(map[string]bool)
	for st, hints := range q.Hints {
		if !domain.IsValidStage(st) {
			return fmt.Errorf("hints reference invalid stage %q", st)
		}
		for _, h := range hints {
			if strings.TrimSpace(h.ID) == "" || hintIDs[h.ID] || strings.TrimSpace(h.Text) == "" {
				return fmt.Errorf("invalid or duplicate hint %q in stage %s", h.ID, st)
			}
			hintIDs[h.ID] = true
		}
	}
	if len(q.Rubric) == 0 {
		return fmt.Errorf("rubric must define at least one dimension")
	}
	dimIDs := make(map[string]bool, len(q.Rubric))
	weightSum := 0
	for _, d := range q.Rubric {
		if strings.TrimSpace(d.ID) == "" || dimIDs[d.ID] {
			return fmt.Errorf("duplicate or empty rubric dimension id %q", d.ID)
		}
		if d.Weight <= 0 {
			return fmt.Errorf("rubric dimension %q weight must be positive", d.ID)
		}
		weightSum += d.Weight
		for _, scoreKey := range []string{"1", "2", "3", "4"} {
			if strings.TrimSpace(d.Anchors[scoreKey]) == "" {
				return fmt.Errorf("rubric dimension %q missing anchor %s", d.ID, scoreKey)
			}
		}
		if len(d.AlternateApproaches) == 0 {
			return fmt.Errorf("rubric dimension %q must include at least one alternate approach", d.ID)
		}
		for _, st := range d.Stages {
			if !domain.IsValidStage(st) {
				return fmt.Errorf("rubric dimension %q references invalid stage %q", d.ID, st)
			}
		}
		dimIDs[d.ID] = true
	}
	if weightSum != 100 {
		return fmt.Errorf("rubric weights must sum to 100, got %d", weightSum)
	}
	return nil
}

// QuestionQuery defines bounded browse/search filters.
type QuestionQuery struct {
	Search     string
	Difficulty domain.Difficulty
	Topic      domain.Topic
	MaxMinutes int
}

// ListPublished returns public summaries matching filters.
func (c *Catalog) ListPublished(query QuestionQuery) []domain.QuestionManifest {
	search := strings.ToLower(strings.TrimSpace(query.Search))
	out := make([]domain.QuestionManifest, 0, len(c.slugs))
	for _, slug := range c.slugs {
		q := c.latestBySlug[slug]
		if q.EffectiveLifecycleStatus() != domain.LifecyclePublished {
			continue
		}
		if query.Difficulty != "" && q.Difficulty != query.Difficulty {
			continue
		}
		if query.MaxMinutes > 0 && q.EstimatedMinutes > query.MaxMinutes {
			continue
		}
		if query.Topic != "" && !hasTopic(q.Topics, query.Topic) {
			continue
		}
		if search != "" {
			hay := strings.ToLower(q.Title + " " + q.Summary + " " + q.Brief)
			if !strings.Contains(hay, search) {
				continue
			}
		}
		out = append(out, q)
	}
	return out
}

func (c *Catalog) GetLatestPublished(slug string) (domain.QuestionManifest, bool) {
	q, ok := c.latestBySlug[slug]
	if !ok || q.EffectiveLifecycleStatus() != domain.LifecyclePublished {
		return domain.QuestionManifest{}, false
	}
	return q, true
}

// GetVersion returns an exact pinned question version (including withdrawn versions for existing attempts).
func (c *Catalog) GetVersion(slug string, version int) (domain.QuestionManifest, bool) {
	q, ok := c.bySlugVersion[keyFor(slug, version)]
	return q, ok
}

func hasTopic(list []domain.Topic, target domain.Topic) bool {
	for _, t := range list {
		if t == target {
			return true
		}
	}
	return false
}
