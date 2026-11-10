package interfaces

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RegisterRoutes registers all authentication HTTP endpoints onto the chi router.
func (h *AuthHandler) RegisterRoutes(r chi.Router, requireAuth func(http.Handler) http.Handler) {
	r.Route("/auth", func(r chi.Router) {
		// Public authentication routes
		r.Post("/register", h.Register)
		r.Post("/login", h.Login)
		r.Post("/google", h.GoogleAuth)
		r.Post("/guest", h.GuestAuth)
		r.Post("/refresh", h.RefreshToken)
		r.Post("/logout", h.Logout)

		// Protected session routes
		r.Group(func(r chi.Router) {
			r.Use(requireAuth)
			r.Get("/me", h.GetMe)
		})
	})
}
