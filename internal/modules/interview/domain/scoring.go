package domain

import (
	"math"
)

const CoachingDisclaimer = "This debrief is descriptive coaching based only on your submitted checkpoints and board snapshots. It is not a hiring recommendation, and model judgments may be uncertain where evidence is incomplete."

// NumericForRating converts an observed rating band to its 1-4 score, or nil for not_observed.
func NumericForRating(r CriterionRating) (*int, bool) {
	var v int
	switch r {
	case RatingNotObserved:
		return nil, true
	case RatingNeedsWork:
		v = 1
	case RatingDeveloping:
		v = 2
	case RatingMeetsTarget:
		v = 3
	case RatingStrong:
		v = 4
	default:
		return nil, false
	}
	return &v, true
}

// ComputeDebriefAggregate derives the server-owned weighted score and evaluated weight.
// Omits the aggregate when observed dimensions cover less than half of the rubric (< 50%).
func ComputeDebriefAggregate(criteria []CriterionScore) (evaluatedWeight int, totalWeight int, aggregate *float64) {
	weightedSum := 0.0
	for _, c := range criteria {
		totalWeight += c.Weight
		if c.Rating == RatingNotObserved || c.NumericScore == nil {
			continue
		}
		if *c.NumericScore < 1 || *c.NumericScore > 4 {
			continue
		}
		evaluatedWeight += c.Weight
		weightedSum += float64(*c.NumericScore) * float64(c.Weight)
	}
	if totalWeight == 0 || evaluatedWeight < 50 {
		return evaluatedWeight, totalWeight, nil
	}
	score := math.Round((weightedSum/float64(evaluatedWeight))*100) / 100
	return evaluatedWeight, totalWeight, &score
}
