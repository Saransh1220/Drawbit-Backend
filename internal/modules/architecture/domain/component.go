package domain

import (
	"errors"
	"time"
)

const (
	MaxStrokesPerSketch    = 16
	MinPointsPerStroke     = 2
	MaxPointsPerStroke     = 128
	MaxTotalPoints         = 1024
	SketchMaxX             = 100
	SketchMaxY             = 76
	MaxLabelLen            = 80
	MaxDescriptionLen      = 200
	MaxTerms               = 20
	MaxTermLen             = 48
	MinDefaultSize         = 48
	MaxDefaultSize         = 512
	MaxBatchRefs           = 64
	MaxRevisionNumber      = 2147483647
	MaxJSONRequestBytes    = 32 << 10
	MaxPackFileBytes       = 128 << 10
	MaxPackFiles           = 2000
	DefaultComponentWidth  = 160
	DefaultComponentHeight = 124
	DefaultKind            = "node"
	StatusActive           = "active"
	StatusDeprecated       = "deprecated"
	ReservedSlugBundle     = "bundle"
)

var (
	ErrNotFound             = errors.New("architecture component not found")
	ErrRevisionNotFound     = errors.New("architecture component revision not found")
	ErrConflict             = errors.New("architecture component already exists")
	ErrForbidden            = errors.New("only Drawbit administrators can manage architecture components")
	ErrValidation           = errors.New("invalid architecture component input")
	ErrRevisionHashMismatch = errors.New("published revision content hash does not match pack file")
)

var ValidCategories = map[string]bool{
	"Cloud":          true,
	"Infrastructure": true,
	"Storage":        true,
	"Clients":        true,
	"Messaging":      true,
	"Networking":     true,
	"Security":       true,
	"Observability":  true,
	"DevOps":         true,
}

var ValidProviders = map[string]bool{
	"aws":           true,
	"azure":         true,
	"gcp":           true,
	"kubernetes":    true,
	"database":      true,
	"messaging":     true,
	"client":        true,
	"networking":    true,
	"security":      true,
	"observability": true,
	"devops":        true,
	"generic":       true,
}

var ValidKinds = map[string]bool{
	"node": true,
}

var ValidStatuses = map[string]bool{
	StatusActive:     true,
	StatusDeprecated: true,
}

// Sketch is bounded normalized polyline geometry in [0..100] x [0..76].
type Sketch [][][]float64

type Component struct {
	Slug           string    `json:"slug"`
	Label          string    `json:"label"`
	Description    string    `json:"description"`
	Category       string    `json:"category"`
	Provider       string    `json:"provider"`
	Kind           string    `json:"kind"`
	Keywords       []string  `json:"keywords"`
	Aliases        []string  `json:"aliases"`
	DefaultWidth   int       `json:"defaultWidth"`
	DefaultHeight  int       `json:"defaultHeight"`
	Status         string    `json:"status"`
	Featured       bool      `json:"featured"`
	LatestRevision int       `json:"latestRevision"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

type ComponentRevision struct {
	Slug        string    `json:"slug"`
	Revision    int       `json:"revision"`
	Strokes     Sketch    `json:"strokes"`
	ContentHash string    `json:"contentHash"`
	PublishedBy *string   `json:"publishedBy,omitempty"`
	PublishedAt time.Time `json:"publishedAt"`
}

type ComponentWithStrokes struct {
	Component
	Revision    int       `json:"revision"`
	Strokes     Sketch    `json:"strokes"`
	ContentHash string    `json:"contentHash"`
	PublishedAt time.Time `json:"publishedAt"`
}

type ComponentRef struct {
	Slug     string
	Revision int // 0 means latest
}

func (r ComponentRef) CanonicalKey() string {
	if r.Revision > 0 {
		return r.Slug + "@" + itoa(r.Revision)
	}
	return r.Slug
}

type CreateComponentInput struct {
	Slug          string
	Label         string
	Description   string
	Category      string
	Provider      string
	Kind          string
	Keywords      []string
	Aliases       []string
	DefaultWidth  int
	DefaultHeight int
	Featured      bool
	Strokes       Sketch
}

type UpdateComponentInput struct {
	Label         *string
	Description   *string
	Category      *string
	Provider      *string
	Keywords      *[]string
	Aliases       *[]string
	DefaultWidth  *int
	DefaultHeight *int
	Status        *string
	Featured      *bool
}

type PackRevision struct {
	Revision    int    `json:"revision"`
	ContentHash string `json:"contentHash"`
	Strokes     Sketch `json:"strokes"`
}

type PackComponent struct {
	Slug          string         `json:"slug"`
	Label         string         `json:"label"`
	Description   string         `json:"description"`
	Category      string         `json:"category"`
	Provider      string         `json:"provider"`
	Kind          string         `json:"kind"`
	Keywords      []string       `json:"keywords"`
	Aliases       []string       `json:"aliases"`
	DefaultWidth  int            `json:"defaultWidth"`
	DefaultHeight int            `json:"defaultHeight"`
	Status        string         `json:"status"`
	Featured      bool           `json:"featured"`
	Revisions     []PackRevision `json:"revisions"`
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
