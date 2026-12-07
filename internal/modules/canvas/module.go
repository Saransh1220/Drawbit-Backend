package canvas

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/drawbit/backend/internal/gateway/middleware"
	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/internal/modules/canvas/infrastructure"
	"github.com/drawbit/backend/internal/modules/canvas/interfaces"
	"github.com/drawbit/backend/internal/shared/config"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Module struct {
	handler *interfaces.Handler
	plus    func(http.Handler) http.Handler
	service *application.Service
	logger  *slog.Logger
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
	access := func(ctx context.Context, actor, workspace, canvas string) (int64, string, error) {
		if !application.UUID(workspace) || !application.UUID(canvas) {
			return 0, "", api.NewNotFound("Canvas")
		}
		revision, name, err := repo.LiveTeamAccess(ctx, actor, workspace, canvas)
		if errors.Is(err, application.ErrMissing) {
			err = api.NewNotFound("Canvas")
		}
		return revision, name, err
	}
	return &Module{handler: interfaces.NewHandler(service, logger, access), plus: middleware.RequireCanvasPlus(repo), service: service, logger: logger}, nil
}

func (m *Module) RunIdleCheckpoints(ctx context.Context) {
	if m.service == nil {
		return
	}
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			batch, cancel := context.WithTimeout(ctx, 8*time.Second)
			err := m.service.CheckpointIdleCanvases(batch)
			cancel()
			if err != nil && ctx.Err() == nil {
				m.logger.Warn("canvas idle checkpoint batch failed")
			}
		}
	}
}

func (m *Module) RegisterRoutes(r chi.Router, auth func(http.Handler) http.Handler, origins []string) {
	m.handler.RegisterRoutes(r, auth, m.plus, origins)
}
