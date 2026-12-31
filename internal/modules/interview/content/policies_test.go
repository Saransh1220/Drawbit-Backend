package content

import (
	"testing"

	"github.com/drawbit/backend/internal/modules/interview/domain"
)

func TestLoadPoliciesValidatesAllQuestionsAndMultipliers(t *testing.T) {
	cat, err := LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := LoadPolicies(cat)
	if err != nil {
		t.Fatalf("LoadPolicies failed: %v", err)
	}
	if len(bundle.Levels) != 3 {
		t.Fatalf("expected 3 levels, got %d", len(bundle.Levels))
	}
	wh, _ := cat.GetLatestPublished("webhook-delivery")
	midWeights := domain.NormalizeRubricWeights(wh.Rubric, bundle.PolicyFor(domain.LevelMid).RubricMultipliers)
	for i, d := range wh.Rubric {
		if midWeights[i] != d.Weight {
			t.Fatalf("mid multiplier should preserve authored weight %d, got %d", d.Weight, midWeights[i])
		}
	}
	for _, lvl := range []domain.CandidateLevel{domain.LevelJunior, domain.LevelMid, domain.LevelSenior} {
		ws := domain.NormalizeRubricWeights(wh.Rubric, bundle.PolicyFor(lvl).RubricMultipliers)
		sum := 0
		for _, w := range ws {
			sum += w
		}
		if sum != 100 {
			t.Fatalf("normalized rubric weights for %s summed to %d, want 100", lvl, sum)
		}
	}
}
