package architecture

import (
	"net/http"

	"github.com/drawbit/backend/internal/modules/architecture/application"
	"github.com/drawbit/backend/internal/modules/architecture/infrastructure"
	"github.com/drawbit/backend/internal/modules/architecture/interfaces"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Module composes the Architecture component catalog module.
type Module struct {
	Service *application.Service
	Handler *interfaces.Handler
}

func NewModule(pool *pgxpool.Pool) *Module {
	repo := infrastructure.NewPostgresRepository(pool)
	service := application.NewService(repo)
	handler := interfaces.NewHandler(service)
	return &Module{
		Service: service,
		Handler: handler,
	}
}

func (m *Module) RegisterRoutes(r chi.Router, requireAuth func(http.Handler) http.Handler) {
	m.Handler.RegisterRoutes(r, requireAuth)
}
