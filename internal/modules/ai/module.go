package ai

import (
	"log/slog"

	"github.com/drawbit/backend/internal/modules/ai/application"
	"github.com/drawbit/backend/internal/modules/ai/infrastructure"
	"github.com/drawbit/backend/internal/modules/ai/interfaces"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/drawbit/backend/internal/shared/crypto"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

type Module struct {
	Handler *interfaces.Handler
	Service *application.Service
	Store   *infrastructure.PostgresStore
}

func NewModule(pool *pgxpool.Pool, redisClient *redis.Client, cfg *config.Config, keyring *crypto.Keyring, logger *slog.Logger) *Module {
	var generator application.Generator
	if cfg.AI.Enabled {
		generator = infrastructure.NewOpenRouterClient(cfg.AI)
	}
	store := infrastructure.NewPostgresStore(pool, keyring)
	limiter := infrastructure.NewRedisLimiter(redisClient, cfg.AI)
	service := application.NewService(
		cfg.AI,
		cfg.Billing.MonthlyCredits,
		generator,
		store,
		limiter,
		application.WithLogger(logger),
	)
	return &Module{
		Handler: interfaces.NewHandler(service),
		Service: service,
		Store:   store,
	}
}
