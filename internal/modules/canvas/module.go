package canvas

import (
	"log/slog"
	"net/http"

	"github.com/drawbit/backend/internal/gateway/middleware"
	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/internal/modules/canvas/infrastructure"
	"github.com/drawbit/backend/internal/modules/canvas/interfaces"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Module struct {
	handler *interfaces.Handler
	plus    func(http.Handler) http.Handler
}

func NewModule(pool *pgxpool.Pool, cfg config.CryptoConfig, logger *slog.Logger) (*Module, error) {
	keys, err := cfg.CanvasKeyring()
	if err != nil {
		return nil, err
	}
	repo := infrastructure.NewRepository(pool)
	var service *application.Service
	if keys != nil {
		service = application.NewService(repo, keys)
	}
	return &Module{handler: interfaces.NewHandler(service, logger), plus: middleware.RequireCanvasPlus(repo)}, nil
}

func (m *Module) RegisterRoutes(r chi.Router, auth func(http.Handler) http.Handler) {
	m.handler.RegisterRoutes(r, auth, m.plus)
}
