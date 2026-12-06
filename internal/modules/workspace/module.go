package workspace

import (
	"github.com/drawbit/backend/internal/modules/workspace/application"
	"github.com/drawbit/backend/internal/modules/workspace/infrastructure"
	"github.com/drawbit/backend/internal/modules/workspace/interfaces"
	"github.com/jackc/pgx/v5/pgxpool"
)

func NewModule(pool *pgxpool.Pool) *interfaces.Handler {
	return interfaces.New(application.New(infrastructure.New(pool)))
}
