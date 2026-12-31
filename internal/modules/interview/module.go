package interview

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	aiApp "github.com/drawbit/backend/internal/modules/ai/application"
	aiInfra "github.com/drawbit/backend/internal/modules/ai/infrastructure"
	"github.com/drawbit/backend/internal/modules/interview/application"
	"github.com/drawbit/backend/internal/modules/interview/content"
	"github.com/drawbit/backend/internal/modules/interview/infrastructure"
	"github.com/drawbit/backend/internal/modules/interview/interfaces"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Module struct {
	Handler *interfaces.Handler
	Service *application.Service
	Catalog *content.Catalog
	logger  *slog.Logger
}

func NewModule(
	pool *pgxpool.Pool,
	aiStore *aiInfra.PostgresStore,
	generator aiApp.Generator,
	limiter aiApp.Limiter,
	cfg *config.Config,
	logger *slog.Logger,
) (*Module, error) {
	cat, err := content.LoadEmbedded()
	if err != nil {
		return nil, err
	}
	policies, err := content.LoadPolicies(cat)
	if err != nil {
		return nil, err
	}
	var toolGen application.ToolStreamGenerator
	if g, ok := generator.(application.ToolStreamGenerator); ok {
		toolGen = g
	}
	store := infrastructure.NewPostgresStore(pool, aiStore)
	if pool != nil {
		seedCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		now := time.Now().UTC()
		if err := store.SeedCatalog(seedCtx, cat.All(), now); err != nil && logger != nil {
			logger.Warn("interview catalog seed skipped or failed; run migrate up and cmd/seed-interview-catalog", "error", err.Error())
		}
		if err := store.SeedPolicies(seedCtx, policies.Levels, policies.StageCriteria, now); err != nil && logger != nil {
			logger.Warn("interview policy seed skipped or failed; run migrate up", "error", err.Error())
		}
		cancel()
	}
	enabled := cfg.AI.Enabled && cfg.AI.InterviewEnabled && toolGen != nil
	svc := application.NewService(
		enabled,
		cfg.AI,
		cfg.Billing.MonthlyCredits,
		cat,
		store,
		toolGen,
		limiter,
		application.WithLogger(logger),
		application.WithPolicies(policies),
	)
	return &Module{
		Handler: interfaces.NewHandler(svc),
		Service: svc,
		Catalog: cat,
		logger:  logger,
	}, nil
}

func (m *Module) RegisterRoutes(r chi.Router, requireAuth func(http.Handler) http.Handler) {
	if m == nil || m.Handler == nil {
		return
	}
	m.Handler.RegisterRoutes(r, requireAuth)
}

func (m *Module) RunRetentionCleanup(ctx context.Context) {
	if m == nil || m.Service == nil {
		return
	}
	purgeTicker := time.NewTicker(15 * time.Minute)
	leaseTicker := time.NewTicker(2 * time.Minute)
	defer purgeTicker.Stop()
	defer leaseTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-leaseTicker.C:
			batch, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, err := m.Service.SweepExpiredLeases(batch, time.Now().UTC())
			cancel()
			if err != nil && ctx.Err() == nil && m.logger != nil {
				m.logger.Warn("interview expired lease sweep failed")
			}
		case <-purgeTicker.C:
			batch, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, err := m.Service.PurgeExpired(batch, time.Now().UTC())
			cancel()
			if err != nil && ctx.Err() == nil && m.logger != nil {
				m.logger.Warn("interview retention cleanup failed")
			}
		}
	}
}
