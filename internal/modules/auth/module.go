package auth

import (
	"log/slog"
	"net/http"

	"github.com/drawbit/backend/internal/modules/auth/application"
	"github.com/drawbit/backend/internal/modules/auth/infrastructure"
	"github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/drawbit/backend/internal/shared/config"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Module represents the fully initialized Authentication module (Composition Root).
type Module struct {
	Handler      *interfaces.AuthHandler
	Service      *application.AuthService
	TokenService *application.TokenService
}

// NewModule wires together all repositories, strategies, services, and handlers for Auth.
func NewModule(pool *pgxpool.Pool, cfg *config.Config, logger *slog.Logger) *Module {
	// 1. Repositories (Infrastructure Layer)
	userRepo := infrastructure.NewPostgresUserRepository(pool)
	tokenRepo := infrastructure.NewPostgresRefreshTokenRepository(pool)

	// 2. Strategies (Application Layer - Strategy Pattern)
	googleStrategy := application.NewGoogleAuthStrategy(userRepo, cfg.Auth.GoogleClientID)
	guestStrategy := application.NewGuestAuthStrategy(userRepo)
	emailPasswordStrategy := application.NewEmailPasswordAuthStrategy(userRepo)

	// 3. Strategy Factory (Application Layer - Factory Pattern)
	strategyFactory := application.NewStrategyFactory(googleStrategy, guestStrategy, emailPasswordStrategy)

	// 4. Token Service (Application Layer)
	tokenService := application.NewTokenService(
		cfg.Auth.JWTSecret,
		cfg.Auth.JWTIssuer,
		cfg.Auth.AccessTokenTTL,
		cfg.Auth.RefreshTokenTTL,
	)

	// 5. Auth Service (Application Layer - Orchestrator)
	authService := application.NewAuthService(userRepo, tokenRepo, strategyFactory, tokenService)

	// 6. HTTP Handler (Interfaces Layer)
	handler := interfaces.NewAuthHandler(authService, cfg.Server.Env == "production")

	logger.Info("Auth module initialized successfully")

	return &Module{
		Handler:      handler,
		Service:      authService,
		TokenService: tokenService,
	}
}

// RegisterRoutes registers the authentication HTTP endpoints.
func (m *Module) RegisterRoutes(r chi.Router, requireAuth func(http.Handler) http.Handler) {
	m.Handler.RegisterRoutes(r, requireAuth)
}
