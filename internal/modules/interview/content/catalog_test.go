package content

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/interview/domain"
)

func TestLoadEmbeddedCatalogAndPublicProjection(t *testing.T) {
	cat, err := LoadEmbedded()
	if err != nil {
		t.Fatalf("LoadEmbedded failed: %v", err)
	}
	all := cat.All()
	latest := cat.ListPublished(QuestionQuery{})
	if len(latest) != 15 {
		t.Fatalf("expected 15 latest published questions, got %d", len(latest))
	}
	if len(all) < len(latest) {
		t.Fatalf("expected at least %d total manifests, got %d", len(latest), len(all))
	}

	knownSlugs := make(map[string]bool, len(latest))
	seenSort := make(map[int]string, len(latest))
	slugSort := make(map[string]int, len(latest))
	for _, q := range latest {
		knownSlugs[q.Slug] = true
		slugSort[q.Slug] = q.SortOrder
		if prev, dup := seenSort[q.SortOrder]; dup {
			t.Fatalf("duplicate sortOrder %d shared by %s and %s", q.SortOrder, prev, q.Slug)
		}
		seenSort[q.SortOrder] = q.Slug
	}
	for _, q := range all {
		if wantSort, ok := slugSort[q.Slug]; ok && q.SortOrder != wantSort {
			t.Fatalf("manifest %s@%d sortOrder %d disagrees with latest %d", q.Slug, q.Version, q.SortOrder, wantSort)
		}

		if q.EffectiveLifecycleStatus() != domain.LifecyclePublished {
			t.Fatalf("expected %s to be published, got %s", q.Slug, q.EffectiveLifecycleStatus())
		}
		pub := q.ProjectPublic()
		raw, err := json.Marshal(pub)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, secret := range []string{"canonicalAnswer", "disclosurePolicy", "expectedReasoning", "scoringAnchors", "alternateApproaches", "commonOmissions", "rubric\":"} {
			if strings.Contains(text, secret) {
				t.Fatalf("public projection of %s leaked private field %q", q.Slug, secret)
			}
		}
		if len(pub.Stages) != 5 {
			t.Fatalf("expected 5 stages for %s, got %d", q.Slug, len(pub.Stages))
		}
		for _, st := range pub.Stages {
			if len(st.Checklist) == 0 || len(st.StarterQuestions) == 0 || st.ExampleFormat == nil || len(st.ExampleFormat.Lines) == 0 || st.Tip == "" {
				t.Fatalf("question %s stage %s missing backend-driven guidance fields", q.Slug, st.ID)
			}
		}
		if len(pub.HintCounts) != 5 {
			t.Fatalf("expected hintCounts map for all 5 stages on %s", q.Slug)
		}
		for st, hs := range q.Hints {
			if pub.HintCounts[st] != len(hs) {
				t.Fatalf("hintCount mismatch for %s stage %s: got %d want %d", q.Slug, st, pub.HintCounts[st], len(hs))
			}
		}
		if c1, c2 := ContentChecksum(q), q.Checksum(); c1 != c2 || len(c1) != 64 {
			t.Fatalf("unstable checksum for %s", q.Slug)
		}
	}

	for _, q := range all {
		for _, next := range q.NextPracticeSlugs {
			if !knownSlugs[next] {
				t.Fatalf("question %s nextPracticeSlugs references unknown slug %q", q.Slug, next)
			}
		}
	}

	// Ensure webhook-delivery still matches leak check for authored private text.
	wh, ok := cat.GetLatestPublished("webhook-delivery")
	if !ok {
		t.Fatal("expected webhook-delivery v1 to be published")
	}
	whRaw, _ := json.Marshal(wh.ProjectPublic())
	for _, secret := range []string{"15 seconds", "hint_bc_1"} {
		if strings.Contains(string(whRaw), secret) {
			t.Fatalf("public projection leaked private content %q", secret)
		}
	}

	if len(cat.ListPublished(QuestionQuery{Topic: domain.TopicAsync, Search: "ticketing"})) != 1 {
		t.Fatal("expected search/topic filter to match webhook-delivery")
	}
	if len(cat.ListPublished(QuestionQuery{Difficulty: domain.DifficultyFoundations})) < 3 {
		t.Fatal("expected at least 3 foundations questions")
	}
	if len(cat.ListPublished(QuestionQuery{Difficulty: domain.DifficultyAdvanced})) < 4 {
		t.Fatal("expected at least 4 advanced questions")
	}
	if len(Topics()) != 5 || len(Difficulties()) != 3 || len(DurationOptions()) < 3 || len(StageFlow()) != 5 {
		t.Fatal("expected complete backend taxonomy and stage flow")
	}

	// Verify append-only v2 errata preserve pinned v1 manifests while promoting v2 as latest.
	for _, slug := range []string{"ridesharing-dispatch", "metrics-alerting", "social-feed"} {
		v1, ok := cat.GetVersion(slug, 1)
		if !ok || v1.Version != 1 {
			t.Fatalf("expected pinned %s@1 to remain available", slug)
		}
		latestQ, ok := cat.GetLatestPublished(slug)
		if !ok || latestQ.Version != 2 {
			t.Fatalf("expected %s latest published version to be 2, got ok=%v v=%d", slug, ok, latestQ.Version)
		}
	}
}

func TestValidateManifestRejectsBadWeightsAndLeakOrdering(t *testing.T) {
	cat, err := LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	base, _ := cat.GetLatestPublished("webhook-delivery")

	badWeight := base
	badWeight.Rubric = append([]domain.RubricDimension(nil), base.Rubric...)
	badWeight.Rubric[0].Weight = 10
	if err := ValidateManifest(badWeight); err == nil {
		t.Fatal("expected invalid weight sum to fail validation")
	}

	badConstraint := base
	badConstraint.Constraints = []domain.ConstraintVariant{{
		ID:                 "early",
		EligibleAfterStage: domain.StageBriefClarify,
		Title:              "Early",
		DisplayText:        "Too early",
		ExpectedReasoning:  "No",
	}}
	if err := ValidateManifest(badConstraint); err == nil {
		t.Fatal("expected constraint revealing before high_level_design to fail validation")
	}
}

func TestRequirementsExamplesUnlockWithQuestionHint(t *testing.T) {
	cat, err := LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range cat.All() {
		t.Run(q.Slug, func(t *testing.T) {
			a := domain.Attempt{Mode: domain.ModeGuided, Stage: domain.StageBriefClarify}
			now := time.Now()
			PopulateAttemptViews(&a, q, now)
			if a.RequirementExamples != nil {
				t.Fatal("examples appeared before using a hint")
			}
			a.ShownHints[domain.StageBriefClarify] = q.Hints[domain.StageBriefClarify][:1]
			PopulateAttemptViews(&a, q, now)
			if a.RequirementExamples == nil || a.RequirementExamples.Functional == "" ||
				a.RequirementExamples.NonFunctional == "" {
				t.Fatal("question is missing a functional or non-functional example")
			}
			a.Mode = domain.ModeMock
			PopulateAttemptViews(&a, q, now)
			if a.RequirementExamples != nil {
				t.Fatal("examples appeared in mock mode")
			}
		})
	}
}
