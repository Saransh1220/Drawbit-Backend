package ai

import (
	"context"
	"log/slog"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/application"
	"github.com/drawbit/backend/internal/modules/ai/infrastructure"
	"github.com/drawbit/backend/internal/modules/ai/interfaces"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/drawbit/backend/internal/shared/crypto"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

type Module struct {
	Handler           *interfaces.Handler
	Service           *application.Service
	TranscribeService *application.TranscribeService
	Store             *infrastructure.PostgresStore
	Generator         application.Generator
	Limiter           application.Limiter
	logger            *slog.Logger
}

func NewModule(pool *pgxpool.Pool, redisClient *redis.Client, cfg *config.Config, keyring *crypto.Keyring, logger *slog.Logger, opts ...application.Option) *Module {
	var generator application.Generator
	if cfg.AI.Enabled {
		generator = infrastructure.NewOpenRouterClient(cfg.AI)
	}
	store := infrastructure.NewPostgresStore(pool, keyring)
	limiter := infrastructure.NewRedisLimiter(redisClient, cfg.AI)
	serviceOpts := append([]application.Option{application.WithLogger(logger)}, opts...)
	service := application.NewService(
		cfg.AI,
		cfg.Billing.MonthlyCredits,
		generator,
		store,
		limiter,
		serviceOpts...,
	)

	var transcriber application.Transcriber
	if cfg.STT.Enabled {
		transcriber = infrastructure.NewGroqClient(cfg.STT)
	}
	sttLimiter := infrastructure.NewRedisSTTLimiter(redisClient, cfg.STT)
	transcribeService := application.NewTranscribeService(
		cfg.STT,
		transcriber,
		store,
		sttLimiter,
		application.WithTranscribeLogger(logger),
	)

	return &Module{
		Handler:           interfaces.NewHandler(service, interfaces.WithTranscribeService(transcribeService)),
		Service:           service,
		TranscribeService: transcribeService,
		Store:             store,
		Generator:         generator,
		Limiter:           limiter,
		logger:            logger,
	}
}

// RunReceiptCleanup periodically clears expired replay payloads and old AI generation receipts.
func (m *Module) RunReceiptCleanup(ctx context.Context) {
	if m == nil || m.Store == nil {
		return
	}
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			batch, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := m.Store.PurgeExpired(batch, time.Now().UTC())
			cancel()
			if err != nil && ctx.Err() == nil && m.logger != nil {
				m.logger.Warn("ai receipt cleanup failed")
			}
		}
	}
}
