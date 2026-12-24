package domain

import (
	"math"
	"strings"
	"testing"
)

func TestValidateSlugAndRefs(t *testing.T) {
	for _, valid := range []string{"redis-cache", "postgresql", "a1", "api-gateway-v2"} {
		if err := ValidateSlug(valid); err != nil {
			t.Fatalf("expected valid slug %q, got %v", valid, err)
		}
	}
	for _, bad := range []string{"", "a", "Redis", "redis_cache", "-redis", "redis-", "redis--cache", "../etc", "bundle", strings.Repeat("a", 65)} {
		if err := ValidateSlug(bad); err == nil {
			t.Fatalf("expected invalid slug %q to fail", bad)
		}
	}

	ref, err := ParseRef("redis-cache@12")
	if err != nil || ref.Slug != "redis-cache" || ref.Revision != 12 {
		t.Fatalf("unexpected ref parse: %+v %v", ref, err)
	}
	for _, badRef := range []string{"", "redis-cache@0", "redis-cache@01", "redis-cache@-1", "redis-cache@+1", "redis-cache@2147483648", "bundle@1", "redis@abc"} {
		if _, err := ParseRef(badRef); err == nil {
			t.Fatalf("expected bad ref %q to fail", badRef)
		}
	}

	refs, err := ParseBatchRefs("redis-cache@1,redis-cache@1,postgresql")
	if err != nil || len(refs) != 2 {
		t.Fatalf("expected deduped 2 refs, got %+v %v", refs, err)
	}
	tooMany := strings.Repeat("redis-cache@1,", MaxBatchRefs+1)
	if _, err := ParseBatchRefs(strings.TrimSuffix(tooMany, ",")); err == nil {
		t.Fatal("expected >64 refs to fail")
	}
}

func TestNormalizeAndValidateSketch(t *testing.T) {
	negZero := math.Copysign(0, -1)
	norm, err := NormalizeAndValidateSketch(Sketch{{{negZero, 10}, {100, 76}}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if math.Signbit(norm[0][0][0]) {
		t.Fatal("expected -0 normalized to +0")
	}

	bad := []Sketch{
		nil,
		{{{5, 5}}},
		{{{math.NaN(), 5}, {10, 10}}},
		{{{math.Inf(1), 5}, {10, 10}}},
		{{{-0.1, 5}, {10, 10}}},
		{{{5, 76.1}, {10, 10}}},
		{{{100.1, 5}, {10, 10}}},
		{{{5}, {10, 10}}},
	}
	for _, s := range bad {
		if _, err := NormalizeAndValidateSketch(s); err == nil {
			t.Fatalf("expected invalid sketch %v to fail", s)
		}
	}

	tooManyStrokes := make(Sketch, MaxStrokesPerSketch+1)
	for i := range tooManyStrokes {
		tooManyStrokes[i] = [][]float64{{1, 2}, {3, 4}}
	}
	if _, err := NormalizeAndValidateSketch(tooManyStrokes); err == nil {
		t.Fatal("expected >16 strokes to fail")
	}

	tooManyPts := make(Sketch, 9)
	for i := range tooManyPts {
		line := make([][]float64, MaxPointsPerStroke)
		for j := range line {
			line[j] = []float64{float64(j % 100), float64(i * 5)}
		}
		tooManyPts[i] = line
	}
	if _, err := NormalizeAndValidateSketch(tooManyPts); err == nil {
		t.Fatal("expected >1024 total points to fail")
	}

	h1, err := CanonicalSketchHash(Sketch{{{1, 2}, {3, 4}}})
	if err != nil {
		t.Fatal(err)
	}
	h2, err := CanonicalSketchHash(Sketch{{{1.0, 2.0}, {3.0, 4.0}}})
	if err != nil || h1 != h2 || len(h1) != 64 {
		t.Fatalf("expected deterministic 64-char hash, got %q %q %v", h1, h2, err)
	}
}

func TestNormalizeAndValidateCreateUpdateAndPack(t *testing.T) {
	created, hash, err := NormalizeAndValidateCreate(CreateComponentInput{
		Slug:     " postgresql ",
		Label:    " PostgreSQL ",
		Category: "Storage",
		Provider: "database",
		Keywords: []string{"sql", "SQL", "  postgres  ", ""},
		Strokes:  Sketch{{{10, 10}, {90, 60}}},
	})
	if err != nil {
		t.Fatalf("unexpected create error: %v", err)
	}
	if created.Slug != "postgresql" || created.DefaultWidth != DefaultComponentWidth || len(created.Keywords) != 2 || len(hash) != 64 {
		t.Fatalf("unexpected normalized create: %+v hash=%q", created, hash)
	}

	if _, _, err := NormalizeAndValidateCreate(CreateComponentInput{
		Slug: "bad-label", Label: "hi\x00there", Category: "Storage", Provider: "database",
		Strokes: Sketch{{{10, 10}, {20, 20}}},
	}); err == nil {
		t.Fatal("expected control char label to fail")
	}

	if _, err := NormalizeAndValidateUpdate(UpdateComponentInput{}); err == nil {
		t.Fatal("expected empty update to fail")
	}
	badStatus := "archived"
	if _, err := NormalizeAndValidateUpdate(UpdateComponentInput{Status: &badStatus}); err == nil {
		t.Fatal("expected unsupported status to fail")
	}
	emptyLabel, badCat, badProv, badDim := "   ", "Bogus", "bogus", 10
	for _, inp := range []UpdateComponentInput{
		{Label: &emptyLabel},
		{Category: &badCat},
		{Provider: &badProv},
		{DefaultWidth: &badDim},
		{DefaultHeight: &badDim},
	} {
		if _, err := NormalizeAndValidateUpdate(inp); err == nil {
			t.Fatalf("expected invalid update %+v to fail", inp)
		}
	}
	validLabel, validDesc, validCat, validProv, validStatus := " Redis ", " Cache ", "Storage", "database", StatusActive
	validTerms, validW, validH, validFeat := []string{"redis", "REDIS"}, 180, 140, true
	upd, err := NormalizeAndValidateUpdate(UpdateComponentInput{
		Label: &validLabel, Description: &validDesc, Category: &validCat, Provider: &validProv,
		Keywords: &validTerms, Aliases: &validTerms, DefaultWidth: &validW, DefaultHeight: &validH,
		Status: &validStatus, Featured: &validFeat,
	})
	if err != nil || *upd.Label != "Redis" || *upd.Description != "Cache" || len(*upd.Keywords) != 1 {
		t.Fatalf("unexpected valid update: %+v %v", upd, err)
	}

	_, err = ValidatePackComponent(PackComponent{
		Slug: "kafka-bus", Label: "Kafka", Category: "Messaging", Provider: "messaging",
		Revisions: []PackRevision{
			{Revision: 1, Strokes: Sketch{{{1, 2}, {9, 10}}}, ContentHash: "0000000000000000000000000000000000000000000000000000000000000000"},
		},
	})
	if err == nil {
		t.Fatal("expected contentHash mismatch to fail")
	}

	_, err = ValidatePackComponent(PackComponent{
		Slug: "kafka-bus", Label: "Kafka", Category: "Messaging", Provider: "messaging",
		Revisions: []PackRevision{
			{Revision: 2, Strokes: Sketch{{{1, 2}, {9, 10}}}},
		},
	})
	if err == nil {
		t.Fatal("expected non-contiguous revisions to fail")
	}
}
