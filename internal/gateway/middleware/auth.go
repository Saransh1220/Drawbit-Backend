package middleware

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/drawbit/backend/internal/modules/auth/application"
	"github.com/drawbit/backend/internal/modules/auth/interfaces"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
)

// Typed context keys for authenticated user information.
type contextKey string

const (
	contextKeyExpiresAt   contextKey = "accessExpiresAt"
	ContextKeyUserEmail   contextKey = "userEmail"
	ContextKeyUserTier    contextKey = "userTier"
	ContextKeyIsAdmin     contextKey = "isAdmin"
	ContextKeyIsAnonymous contextKey = "isAnonymous"
)

// AuthMiddleware provides HTTP authentication middleware based on JWT tokens.
type AuthMiddleware struct {
	tokenService *application.TokenService
}

func NewAuthMiddleware(tokenService *application.TokenService) *AuthMiddleware {
	return &AuthMiddleware{tokenService: tokenService}
}

// RequireAuth enforces that a valid Bearer token exists in the request.
func (m *AuthMiddleware) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenString := extractToken(r)
		if tokenString == "" {
			response.Error(w, appErrors.NewUnauthorized("missing or invalid authorization header"))
			return
		}

		claims, err := m.tokenService.ValidateAccessToken(tokenString)
		if err != nil {
			response.Error(w, err)
			return
		}

		ctx := injectClaims(r.Context(), claims)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// OptionalAuth inspects for a token if present, but does not block unauthenticated requests.
func (m *AuthMiddleware) OptionalAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenString := extractToken(r)
		if tokenString != "" {
			if claims, err := m.tokenService.ValidateAccessToken(tokenString); err == nil {
				r = r.WithContext(injectClaims(r.Context(), claims))
			}
		}
		next.ServeHTTP(w, r)
	})
}

func extractToken(r *http.Request) string {
	authHeader := r.Header.Get("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		return strings.TrimPrefix(authHeader, "Bearer ")
	}
	return ""
}

func injectClaims(ctx context.Context, claims *application.CustomClaims) context.Context {
	if claims.ExpiresAt != nil {
		ctx = context.WithValue(ctx, contextKeyExpiresAt, claims.ExpiresAt.Time)
	}
	ctx = context.WithValue(ctx, interfaces.ContextKeyUserID, claims.UserID)
	ctx = context.WithValue(ctx, ContextKeyUserEmail, claims.Email)
	ctx = context.WithValue(ctx, ContextKeyUserTier, claims.SubscriptionTier)
	ctx = context.WithValue(ctx, ContextKeyIsAdmin, claims.IsAdmin)
	ctx = context.WithValue(ctx, ContextKeyIsAnonymous, claims.IsAnonymous)
	return ctx
}

func AccessTokenExpiresAt(ctx context.Context) time.Time {
	expires, _ := ctx.Value(contextKeyExpiresAt).(time.Time)
	return expires
}
