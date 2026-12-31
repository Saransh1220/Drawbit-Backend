package gateway

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/drawbit/backend/internal/gateway/middleware"
	"github.com/drawbit/backend/internal/modules/ai"
	"github.com/drawbit/backend/internal/modules/architecture"
	"github.com/drawbit/backend/internal/modules/auth"
	"github.com/drawbit/backend/internal/modules/billing/interfaces"
	"github.com/drawbit/backend/internal/modules/canvas"
	"github.com/drawbit/backend/internal/modules/interview"
	workspaceHTTP "github.com/drawbit/backend/internal/modules/workspace/interfaces"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
	chiMiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// RouterDeps encapsulates all runtime dependencies needed to construct the HTTP router.
type RouterDeps struct {
	Config             *config.Config
	Logger             *slog.Logger
	DBPool             *pgxpool.Pool
	RedisClient        *redis.Client
	AuthModule         *auth.Module
	BillingHandler     *interfaces.Handler
	ArchitectureModule *architecture.Module
	CanvasModule       *canvas.Module
	WorkspaceModule    *workspaceHTTP.Handler
	AIModule           *ai.Module
	InterviewModule    *interview.Module
}

// NewRouter builds and configures the root Chi HTTP router with all middlewares and routes.
func NewRouter(deps RouterDeps) http.Handler {
	r := chi.NewRouter()

	// Global Middlewares
	r.Use(chiMiddleware.RequestID)
	r.Use(middleware.NewCORSMiddleware(deps.Config.CORS.AllowedOrigins))
	r.Use(middleware.RequestLogger(deps.Logger))
	r.Use(chiMiddleware.Recoverer)

	// Rate limiter (50 req/sec, burst 100 per IP)
	rateLimiter := middleware.NewIPRateLimiter(50, 100)
	r.Use(rateLimiter.Limit)

	// Liveness Probe
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		response.OK(w, map[string]any{
			"status": "healthy",
			"time":   time.Now().UTC(),
		})
	})

	// Readiness Probe (verifies database and redis connections)
	r.Get("/ready", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()

		dbErr := deps.DBPool.Ping(ctx)
		redisErr := deps.RedisClient.Ping(ctx).Err()

		if dbErr != nil || redisErr != nil {
			response.JSON(w, http.StatusServiceUnavailable, map[string]any{
				"status": "not_ready",
				"db":     dbErr == nil,
				"redis":  redisErr == nil,
			})
			return
		}

		response.OK(w, map[string]any{
			"status": "ready",
			"db":     true,
			"redis":  true,
		})
	})

	// Auth Middleware
	authMiddleware := middleware.NewAuthMiddleware(deps.AuthModule.TokenService)

	// API v1 Routes
	r.Route("/api/v1", func(v1 chi.Router) {
		// Register Auth module endpoints
		deps.AuthModule.RegisterRoutes(v1, authMiddleware.RequireAuth)
		deps.BillingHandler.RegisterRoutes(v1, authMiddleware.RequireAuth)

		if deps.ArchitectureModule != nil {
			deps.ArchitectureModule.RegisterRoutes(v1, authMiddleware.RequireAuth)
		}
		if deps.CanvasModule != nil {
			deps.CanvasModule.RegisterRoutes(v1, authMiddleware.RequireAuth, deps.Config.CORS.AllowedOrigins)
		}
		if deps.WorkspaceModule != nil {
			deps.WorkspaceModule.RegisterRoutes(v1, authMiddleware.RequireAuth)
		}
		if deps.AIModule != nil && deps.AIModule.Handler != nil {
			deps.AIModule.Handler.RegisterRoutes(v1, authMiddleware.RequireAuth)
		}
		if deps.InterviewModule != nil {
			deps.InterviewModule.RegisterRoutes(v1, authMiddleware.RequireAuth)
		}
	})

	return r
}
