package middleware

import (
	"net/http"

	"github.com/go-chi/cors"
)

// NewCORSMiddleware creates a configured CORS handler according to strict production security rules.
func NewCORSMiddleware(allowedOrigins []string) func(http.Handler) http.Handler {
	return cors.Handler(cors.Options{
		AllowedOrigins:   allowedOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "If-None-Match", "X-CSRF-Token", "X-Request-ID", "X-Asset-Width", "X-Asset-Height"},
		ExposedHeaders:   []string{"ETag", "Link", "X-Request-ID", "Retry-After"},
		AllowCredentials: true,
		MaxAge:           300, // Maximum value for preflight cache in seconds
	})
}
