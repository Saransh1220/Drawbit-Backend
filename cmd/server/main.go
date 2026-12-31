package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/drawbit/backend/internal/gateway"
	"github.com/drawbit/backend/internal/modules/ai"
	aiApp "github.com/drawbit/backend/internal/modules/ai/application"
	"github.com/drawbit/backend/internal/modules/architecture"
	archApp "github.com/drawbit/backend/internal/modules/architecture/application"
	"github.com/drawbit/backend/internal/modules/auth"
	authInfra "github.com/drawbit/backend/internal/modules/auth/infrastructure"
	"github.com/drawbit/backend/internal/modules/billing"
	"github.com/drawbit/backend/internal/modules/canvas"
	canvasHTTP "github.com/drawbit/backend/internal/modules/canvas/interfaces"
	"github.com/drawbit/backend/internal/modules/interview"
	"github.com/drawbit/backend/internal/modules/workspace"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/drawbit/backend/internal/shared/database"
	"github.com/drawbit/backend/internal/shared/redis"
	"github.com/drawbit/backend/internal/shared/storage"
)

func main() {
	// 1. Initialize Logger
	var handler slog.Handler
	if os.Getenv("ENV") == "production" {
		handler = slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})
	} else {
		handler = slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug})
	}
	logger := slog.New(handler)
	slog.SetDefault(logger)

	logger.Info("Starting Drawbit Backend Service...")

	// 2. Load Configuration
	cfg, err := config.Load()
	if err != nil {
		logger.Error("Failed to load configuration", "error", err)
		os.Exit(1)
	}

	ctx := context.Background()

	// 3. Initialize PostgreSQL Connection Pool
	dbPool, err := database.NewPool(ctx, cfg.Database, logger)
	if err != nil {
		logger.Error("Failed to connect to database", "error", err)
		os.Exit(1)
	}
	defer dbPool.Close()

	// 4. Initialize Redis Client
	redisClient, err := redis.NewClient(ctx, cfg.Redis, logger)
	if err != nil {
		logger.Error("Failed to connect to redis", "error", err)
		os.Exit(1)
	}
	defer redisClient.Close()

	// 5. Initialize Modules (Modular Monolith)
	authModule := auth.NewModule(dbPool, cfg, logger)
	if cfg.Auth.BootstrapAdminEmail != "" {
		userRepo := authInfra.NewPostgresUserRepository(dbPool)
		found, isAnon, err := userRepo.SetAdminByEmail(ctx, cfg.Auth.BootstrapAdminEmail, true)
		if err != nil {
			logger.Error("Failed to run BOOTSTRAP_ADMIN_EMAIL check", "error", err)
		} else if !found {
			logger.Warn("BOOTSTRAP_ADMIN_EMAIL user is not registered yet; skipping until next restart after signup")
		} else if isAnon {
			logger.Warn("BOOTSTRAP_ADMIN_EMAIL matched an anonymous account; refusing to promote")
		} else {
			logger.Info("Verified admin entitlement for BOOTSTRAP_ADMIN_EMAIL; unset this variable after initial bootstrap")
		}
	}
	architectureModule := architecture.NewModule(dbPool)
	canvasModule, err := canvas.NewModule(dbPool, cfg.Crypto, logger)
	if err != nil {
		logger.Error("Failed to configure cloud canvases", "error", err)
		os.Exit(1)
	}
	r2Client, err := storage.NewR2Client(ctx, cfg.Storage)
	if err != nil {
		logger.Error("Failed to configure Cloudflare R2 storage", "error", err)
		os.Exit(1)
	}
	if r2Client != nil {
		canvasModule.SetObjectStore(r2Client)
		logger.Info("Cloudflare R2 object storage enabled", "bucket", cfg.Storage.Bucket)
	}

	aiKeyring, err := cfg.Crypto.OptionalKeyring()
	if err != nil {
		logger.Error("Failed to configure AI replay encryption keyring", "error", err)
		os.Exit(1)
	}
	aiModule := ai.NewModule(
		dbPool,
		redisClient,
		cfg,
		aiKeyring,
		logger,
		aiApp.WithCatalogProvider(architectureCatalogAdapter{service: architectureModule.Service}),
	)
	interviewModule, err := interview.NewModule(
		dbPool,
		aiModule.Store,
		aiModule.Generator,
		aiModule.Limiter,
		cfg,
		logger,
	)
	if err != nil {
		logger.Error("Failed to initialize interview module", "error", err)
		os.Exit(1)
	}

	// 6. Build HTTP Router
	checkpointContext, stopCheckpoints := context.WithCancel(ctx)
	defer stopCheckpoints()
	canvasModule.SetStudioBus(canvasHTTP.NewStudioBus(checkpointContext, redisClient, cfg.Auth.JWTSecret))
	go canvasModule.RunIdleCheckpoints(checkpointContext)
	go canvasModule.RunStudioCleanup(checkpointContext)
	go canvasModule.RunAssetCleanup(checkpointContext)
	go aiModule.RunReceiptCleanup(checkpointContext)
	go interviewModule.RunRetentionCleanup(checkpointContext)
	router := gateway.NewRouter(gateway.RouterDeps{
		Config:             cfg,
		Logger:             logger,
		DBPool:             dbPool,
		RedisClient:        redisClient,
		AuthModule:         authModule,
		BillingHandler:     billing.NewModule(dbPool, cfg),
		ArchitectureModule: architectureModule,
		CanvasModule:       canvasModule,
		WorkspaceModule:    workspace.NewModule(dbPool),
		AIModule:           aiModule,
		InterviewModule:    interviewModule,
	})

	// 7. Start HTTP Server
	server := gateway.NewServer(cfg, router, logger)
	if err := server.Start(); err != nil {
		logger.Error("Server terminated unexpectedly", "error", err)
		os.Exit(1)
	}
}

type architectureCatalogAdapter struct {
	service *archApp.Service
}

func (a architectureCatalogAdapter) ListActiveCatalog(ctx context.Context) ([]aiApp.CatalogEntry, error) {
	manifest, err := a.service.ListManifest(ctx, false)
	if err != nil {
		return nil, err
	}
	entries := make([]aiApp.CatalogEntry, 0, len(manifest.Components))
	for _, item := range manifest.Components {
		entries = append(entries, aiApp.CatalogEntry{
			Slug:     item.Slug,
			Label:    item.Label,
			Category: item.Category,
			Aliases:  item.Aliases,
		})
	}
	return entries, nil
}
