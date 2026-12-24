package interfaces

import "github.com/drawbit/backend/internal/modules/architecture/domain"

type createComponentRequest struct {
	Slug          string        `json:"slug"`
	Label         string        `json:"label"`
	Description   string        `json:"description"`
	Category      string        `json:"category"`
	Provider      string        `json:"provider"`
	Kind          string        `json:"kind"`
	Keywords      []string      `json:"keywords"`
	Aliases       []string      `json:"aliases"`
	DefaultWidth  int           `json:"defaultWidth"`
	DefaultHeight int           `json:"defaultHeight"`
	Featured      bool          `json:"featured"`
	Strokes       domain.Sketch `json:"strokes"`
}

type publishRevisionRequest struct {
	Strokes domain.Sketch `json:"strokes"`
}

type updateComponentRequest struct {
	Label         *string   `json:"label"`
	Description   *string   `json:"description"`
	Category      *string   `json:"category"`
	Provider      *string   `json:"provider"`
	Keywords      *[]string `json:"keywords"`
	Aliases       *[]string `json:"aliases"`
	DefaultWidth  *int      `json:"defaultWidth"`
	DefaultHeight *int      `json:"defaultHeight"`
	Status        *string   `json:"status"`
	Featured      *bool     `json:"featured"`
}
