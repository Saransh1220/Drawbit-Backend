package canvas

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/drawbit/backend/internal/gateway/middleware"
	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/internal/modules/canvas/infrastructure"
	"github.com/drawbit/backend/internal/modules/canvas/interfaces"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Module struct {
	handler       *interfaces.Handler
	plus          func(http.Handler) http.Handler
	service       *application.Service
	repo          *infrastructure.Repository
	logger        *slog.Logger
	objectStore   application.ObjectStore
	studioPruning bool
	studioBus     *interfaces.StudioBus
}

func (m *Module) SetStudioBus(bus *interfaces.StudioBus) {
	m.studioBus = bus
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
	return &Module{handler: interfaces.NewHandler(service, logger), plus: middleware.RequireCanvasPlus(repo), service: service, repo: repo, logger: logger, studioPruning: cfg.StudioPruningEnabled}, nil
}

func (m *Module) SetObjectStore(store application.ObjectStore) {
	if m != nil && m.service != nil && store != nil {
		m.service.SetObjectStore(store)
		m.objectStore = store
	}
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
	m.handler.RegisterRoutes(r, auth, m.plus)
	m.handler.RegisterStudioRoutes(r, auth, origins, m.repo, m.studioPruning, m.studioBus)
}

func (m *Module) RunStudioCleanup(ctx context.Context) {
	if m.service == nil {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			batch, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := m.repo.CleanupExpiredStudio(batch)
			cancel()
			if err != nil && ctx.Err() == nil {
				m.logger.Warn("expired live session cleanup failed")
			}
		}
	}
}

func (m *Module) RunAssetCleanup(ctx context.Context) {
	if m.objectStore == nil {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for range 16 {
				request, cancel := context.WithTimeout(ctx, 5*time.Second)
				found, err := m.repo.CleanupAssetObject(request, m.objectStore.DeleteObject)
				cancel()
				if err != nil && ctx.Err() == nil {
					m.logger.Warn("canvas image cleanup failed")
				}
				if !found || err != nil {
					break
				}
			}
		}
	}
}
