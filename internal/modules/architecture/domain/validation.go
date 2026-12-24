package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func ValidationError(msg string) error {
	return fmt.Errorf("%w: %s", ErrValidation, msg)
}

func ValidateSlug(slug string) error {
	if len(slug) < 2 || len(slug) > 64 || !slugPattern.MatchString(slug) || slug == ReservedSlugBundle {
		return ValidationError("slug must be 2-64 lowercase alphanumeric hyphenated characters and not reserved")
	}
	return nil
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func normalizeTerms(terms []string, field string) ([]string, error) {
	if len(terms) > MaxTerms {
		return nil, ValidationError(fmt.Sprintf("%s must contain at most %d entries", field, MaxTerms))
	}
	out := make([]string, 0, len(terms))
	seen := make(map[string]bool, len(terms))
	for _, raw := range terms {
		term := strings.TrimSpace(raw)
		if term == "" {
			continue
		}
		if hasControlChar(term) || utf8.RuneCountInString(term) > MaxTermLen {
			return nil, ValidationError(fmt.Sprintf("%s entries must be printable and at most %d characters", field, MaxTermLen))
		}
		key := strings.ToLower(term)
		if !seen[key] {
			seen[key] = true
			out = append(out, term)
		}
	}
	return out, nil
}

// NormalizeAndValidateSketch enforces bounds, rejects NaN/Inf, and normalizes -0 to 0.
func NormalizeAndValidateSketch(strokes Sketch) (Sketch, error) {
	if len(strokes) < 1 || len(strokes) > MaxStrokesPerSketch {
		return nil, ValidationError(fmt.Sprintf("strokes must contain 1-%d polylines", MaxStrokesPerSketch))
	}
	total := 0
	normalized := make(Sketch, len(strokes))
	for i, stroke := range strokes {
		if len(stroke) < MinPointsPerStroke || len(stroke) > MaxPointsPerStroke {
			return nil, ValidationError(fmt.Sprintf("each stroke must contain %d-%d points", MinPointsPerStroke, MaxPointsPerStroke))
		}
		total += len(stroke)
		if total > MaxTotalPoints {
			return nil, ValidationError(fmt.Sprintf("total points must not exceed %d", MaxTotalPoints))
		}
		normStroke := make([][]float64, len(stroke))
		for j, p := range stroke {
			if len(p) != 2 {
				return nil, ValidationError("each point must contain exactly [x, y]")
			}
			x, y := p[0], p[1]
			if math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) {
				return nil, ValidationError("coordinates must be finite numbers")
			}
			if x < 0 || x > SketchMaxX || y < 0 || y > SketchMaxY {
				return nil, ValidationError(fmt.Sprintf("coordinates must stay within X [0..%d] and Y [0..%d]", SketchMaxX, SketchMaxY))
			}
			if x == 0 {
				x = 0
			}
			if y == 0 {
				y = 0
			}
			normStroke[j] = []float64{x, y}
		}
		normalized[i] = normStroke
	}
	return normalized, nil
}

// CanonicalSketchHash computes SHA-256 over the compact canonical JSON of validated strokes.
func CanonicalSketchHash(strokes Sketch) (string, error) {
	norm, err := NormalizeAndValidateSketch(strokes)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(norm)
	if err != nil {
		return "", fmt.Errorf("marshal canonical sketch: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func NormalizeAndValidateCreate(input CreateComponentInput) (CreateComponentInput, string, error) {
	input.Slug = strings.TrimSpace(input.Slug)
	input.Label = strings.TrimSpace(input.Label)
	input.Description = strings.TrimSpace(input.Description)
	if input.Kind == "" {
		input.Kind = DefaultKind
	}
	if input.DefaultWidth == 0 {
		input.DefaultWidth = DefaultComponentWidth
	}
	if input.DefaultHeight == 0 {
		input.DefaultHeight = DefaultComponentHeight
	}
	if err := ValidateSlug(input.Slug); err != nil {
		return input, "", err
	}
	if input.Label == "" || utf8.RuneCountInString(input.Label) > MaxLabelLen || hasControlChar(input.Label) {
		return input, "", ValidationError(fmt.Sprintf("label must be printable and 1-%d characters", MaxLabelLen))
	}
	if utf8.RuneCountInString(input.Description) > MaxDescriptionLen || hasControlChar(input.Description) {
		return input, "", ValidationError(fmt.Sprintf("description must be printable and at most %d characters", MaxDescriptionLen))
	}
	if !ValidCategories[input.Category] {
		return input, "", ValidationError("category is not supported")
	}
	if !ValidProviders[input.Provider] {
		return input, "", ValidationError("provider is not supported")
	}
	if !ValidKinds[input.Kind] {
		return input, "", ValidationError("kind is not supported")
	}
	if input.DefaultWidth < MinDefaultSize || input.DefaultWidth > MaxDefaultSize ||
		input.DefaultHeight < MinDefaultSize || input.DefaultHeight > MaxDefaultSize {
		return input, "", ValidationError(fmt.Sprintf("default size must be between %d and %d", MinDefaultSize, MaxDefaultSize))
	}
	keywords, err := normalizeTerms(input.Keywords, "keywords")
	if err != nil {
		return input, "", err
	}
	aliases, err := normalizeTerms(input.Aliases, "aliases")
	if err != nil {
		return input, "", err
	}
	input.Keywords = keywords
	input.Aliases = aliases

	strokes, err := NormalizeAndValidateSketch(input.Strokes)
	if err != nil {
		return input, "", err
	}
	input.Strokes = strokes
	hash, err := CanonicalSketchHash(strokes)
	if err != nil {
		return input, "", err
	}
	return input, hash, nil
}

func NormalizeAndValidateUpdate(input UpdateComponentInput) (UpdateComponentInput, error) {
	hasField := false
	if input.Label != nil {
		hasField = true
		v := strings.TrimSpace(*input.Label)
		if v == "" || utf8.RuneCountInString(v) > MaxLabelLen || hasControlChar(v) {
			return input, ValidationError(fmt.Sprintf("label must be printable and 1-%d characters", MaxLabelLen))
		}
		input.Label = &v
	}
	if input.Description != nil {
		hasField = true
		v := strings.TrimSpace(*input.Description)
		if utf8.RuneCountInString(v) > MaxDescriptionLen || hasControlChar(v) {
			return input, ValidationError(fmt.Sprintf("description must be printable and at most %d characters", MaxDescriptionLen))
		}
		input.Description = &v
	}
	if input.Category != nil {
		hasField = true
		if !ValidCategories[*input.Category] {
			return input, ValidationError("category is not supported")
		}
	}
	if input.Provider != nil {
		hasField = true
		if !ValidProviders[*input.Provider] {
			return input, ValidationError("provider is not supported")
		}
	}
	if input.Keywords != nil {
		hasField = true
		terms, err := normalizeTerms(*input.Keywords, "keywords")
		if err != nil {
			return input, err
		}
		input.Keywords = &terms
	}
	if input.Aliases != nil {
		hasField = true
		terms, err := normalizeTerms(*input.Aliases, "aliases")
		if err != nil {
			return input, err
		}
		input.Aliases = &terms
	}
	if input.DefaultWidth != nil {
		hasField = true
		if *input.DefaultWidth < MinDefaultSize || *input.DefaultWidth > MaxDefaultSize {
			return input, ValidationError(fmt.Sprintf("defaultWidth must be between %d and %d", MinDefaultSize, MaxDefaultSize))
		}
	}
	if input.DefaultHeight != nil {
		hasField = true
		if *input.DefaultHeight < MinDefaultSize || *input.DefaultHeight > MaxDefaultSize {
			return input, ValidationError(fmt.Sprintf("defaultHeight must be between %d and %d", MinDefaultSize, MaxDefaultSize))
		}
	}
	if input.Status != nil {
		hasField = true
		if !ValidStatuses[*input.Status] {
			return input, ValidationError("status must be active or deprecated")
		}
	}
	if input.Featured != nil {
		hasField = true
	}
	if !hasField {
		return input, ValidationError("at least one field must be provided")
	}
	return input, nil
}

func ParseRef(raw string) (ComponentRef, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ComponentRef{}, ValidationError("empty component reference")
	}
	slug, revPart, hasRev := strings.Cut(trimmed, "@")
	if err := ValidateSlug(slug); err != nil {
		return ComponentRef{}, err
	}
	if !hasRev {
		return ComponentRef{Slug: slug}, nil
	}
	if strings.HasPrefix(revPart, "0") || strings.ContainsAny(revPart, "+-") {
		return ComponentRef{}, ValidationError("revision must be a positive integer")
	}
	rev, err := strconv.ParseInt(revPart, 10, 32)
	if err != nil || rev < 1 || rev > MaxRevisionNumber {
		return ComponentRef{}, ValidationError("revision must be a positive 32-bit integer")
	}
	return ComponentRef{Slug: slug, Revision: int(rev)}, nil
}

func ParseBatchRefs(raw string) ([]ComponentRef, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, ValidationError("refs query parameter is required")
	}
	parts := strings.Split(raw, ",")
	if len(parts) > MaxBatchRefs {
		return nil, ValidationError(fmt.Sprintf("at most %d refs may be requested at once", MaxBatchRefs))
	}
	refs := make([]ComponentRef, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		ref, err := ParseRef(part)
		if err != nil {
			return nil, err
		}
		key := ref.CanonicalKey()
		if !seen[key] {
			seen[key] = true
			refs = append(refs, ref)
		}
	}
	return refs, nil
}

func ValidatePackComponent(pack PackComponent) (PackComponent, error) {
	if pack.Status == "" {
		pack.Status = StatusActive
	}
	if !ValidStatuses[pack.Status] {
		return pack, ValidationError("status must be active or deprecated")
	}
	if len(pack.Revisions) == 0 {
		return pack, ValidationError("pack component must include at least one revision")
	}
	first, _, err := NormalizeAndValidateCreate(CreateComponentInput{
		Slug:          pack.Slug,
		Label:         pack.Label,
		Description:   pack.Description,
		Category:      pack.Category,
		Provider:      pack.Provider,
		Kind:          pack.Kind,
		Keywords:      pack.Keywords,
		Aliases:       pack.Aliases,
		DefaultWidth:  pack.DefaultWidth,
		DefaultHeight: pack.DefaultHeight,
		Featured:      pack.Featured,
		Strokes:       pack.Revisions[0].Strokes,
	})
	if err != nil {
		return pack, err
	}
	pack.Slug = first.Slug
	pack.Label = first.Label
	pack.Description = first.Description
	pack.Kind = first.Kind
	pack.Keywords = first.Keywords
	pack.Aliases = first.Aliases
	pack.DefaultWidth = first.DefaultWidth
	pack.DefaultHeight = first.DefaultHeight

	expected := 1
	normRevs := make([]PackRevision, len(pack.Revisions))
	for i, rev := range pack.Revisions {
		if rev.Revision != expected {
			return pack, ValidationError(fmt.Sprintf("%s revisions must be contiguous starting at 1 (got %d, expected %d)", pack.Slug, rev.Revision, expected))
		}
		expected++
		strokes, err := NormalizeAndValidateSketch(rev.Strokes)
		if err != nil {
			return pack, err
		}
		hash, err := CanonicalSketchHash(strokes)
		if err != nil {
			return pack, err
		}
		if rev.ContentHash != "" {
			if !hashPattern.MatchString(rev.ContentHash) || rev.ContentHash != hash {
				return pack, ValidationError(fmt.Sprintf("%s@%d contentHash mismatch", pack.Slug, rev.Revision))
			}
		}
		normRevs[i] = PackRevision{
			Revision:    rev.Revision,
			ContentHash: hash,
			Strokes:     strokes,
		}
	}
	pack.Revisions = normRevs
	return pack, nil
}
