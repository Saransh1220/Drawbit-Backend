package interfaces

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/drawbit/backend/internal/modules/auth/application"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
)

const RefreshTokenCookieName = "drawbit_refresh_token"

// AuthHandler handles HTTP requests for user authentication.
type AuthHandler struct {
	authService  *application.AuthService
	isProduction bool
}

// NewAuthHandler creates a new AuthHandler.
func NewAuthHandler(authService *application.AuthService, isProduction bool) *AuthHandler {
	return &AuthHandler{
		authService:  authService,
		isProduction: isProduction,
	}
}

// Register handles POST /api/v1/auth/register
func (h *AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	var req RegisterRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, appErrors.NewBadRequest("invalid JSON body"))
		return
	}

	result, err := h.authService.Register(r.Context(), req.Email, req.Password, req.DisplayName)
	if err != nil {
		response.Error(w, err)
		return
	}

	h.setRefreshTokenCookie(w, result.RefreshToken)
	response.Created(w, AuthResponse{
		User:         result.User,
		AccessToken:  result.AccessToken,
		RefreshToken: result.RefreshToken,
		ExpiresAt:    result.ExpiresAt,
	})
}

// Login handles POST /api/v1/auth/login
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, appErrors.NewBadRequest("invalid JSON body"))
		return
	}

	result, err := h.authService.Authenticate(r.Context(), "password", application.AuthPayload{
		Email:    req.Email,
		Password: req.Password,
	})
	if err != nil {
		response.Error(w, err)
		return
	}

	h.setRefreshTokenCookie(w, result.RefreshToken)
	response.OK(w, AuthResponse{
		User:         result.User,
		AccessToken:  result.AccessToken,
		RefreshToken: result.RefreshToken,
		ExpiresAt:    result.ExpiresAt,
	})
}

// GoogleAuth handles POST /api/v1/auth/google
func (h *AuthHandler) GoogleAuth(w http.ResponseWriter, r *http.Request) {
	var req GoogleAuthRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, appErrors.NewBadRequest("invalid JSON body"))
		return
	}

	result, err := h.authService.Authenticate(r.Context(), "google", application.AuthPayload{
		IDToken: req.IDToken,
	})
	if err != nil {
		response.Error(w, err)
		return
	}

	h.setRefreshTokenCookie(w, result.RefreshToken)
	response.OK(w, AuthResponse{
		User:         result.User,
		AccessToken:  result.AccessToken,
		RefreshToken: result.RefreshToken,
		ExpiresAt:    result.ExpiresAt,
	})
}

// GuestAuth handles POST /api/v1/auth/guest
func (h *AuthHandler) GuestAuth(w http.ResponseWriter, r *http.Request) {
	var req GuestAuthRequest
	_ = json.NewDecoder(r.Body).Decode(&req) // Body is optional for guest sign-in

	result, err := h.authService.Authenticate(r.Context(), "guest", application.AuthPayload{
		GuestID:     req.GuestID,
		DisplayName: req.DisplayName,
	})
	if err != nil {
		response.Error(w, err)
		return
	}

	h.setRefreshTokenCookie(w, result.RefreshToken)
	response.OK(w, AuthResponse{
		User:         result.User,
		AccessToken:  result.AccessToken,
		RefreshToken: result.RefreshToken,
		ExpiresAt:    result.ExpiresAt,
	})
}

// RefreshToken handles POST /api/v1/auth/refresh
func (h *AuthHandler) RefreshToken(w http.ResponseWriter, r *http.Request) {
	rawToken := ""

	// Check if refresh token was provided in JSON body
	var req RefreshTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err == nil && req.RefreshToken != "" {
		rawToken = req.RefreshToken
	}

	// Fallback to cookie if not in JSON body
	if rawToken == "" {
		if cookie, err := r.Cookie(RefreshTokenCookieName); err == nil && cookie.Value != "" {
			rawToken = cookie.Value
		}
	}

	if rawToken == "" {
		response.Error(w, appErrors.NewUnauthorized("refresh token is required in body or cookie"))
		return
	}

	result, err := h.authService.RefreshToken(r.Context(), rawToken)
	if err != nil {
		h.clearRefreshTokenCookie(w)
		response.Error(w, err)
		return
	}

	h.setRefreshTokenCookie(w, result.RefreshToken)
	response.OK(w, AuthResponse{
		User:         result.User,
		AccessToken:  result.AccessToken,
		RefreshToken: result.RefreshToken,
		ExpiresAt:    result.ExpiresAt,
	})
}

// Logout handles POST /api/v1/auth/logout
func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	rawToken := ""

	var req RefreshTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err == nil && req.RefreshToken != "" {
		rawToken = req.RefreshToken
	}

	if rawToken == "" {
		if cookie, err := r.Cookie(RefreshTokenCookieName); err == nil {
			rawToken = cookie.Value
		}
	}

	if rawToken != "" {
		_ = h.authService.Logout(r.Context(), rawToken)
	}

	h.clearRefreshTokenCookie(w)
	response.OK(w, map[string]string{"message": "logged out successfully"})
}

// GetMe handles GET /api/v1/auth/me
func (h *AuthHandler) GetMe(w http.ResponseWriter, r *http.Request) {
	// User ID is extracted from context set by AuthMiddleware
	userID, ok := r.Context().Value(ContextKeyUserID).(string)
	if !ok || userID == "" {
		response.Error(w, appErrors.NewUnauthorized("unauthenticated request"))
		return
	}

	user, err := h.authService.GetUserProfile(r.Context(), userID)
	if err != nil {
		response.Error(w, err)
		return
	}

	response.OK(w, user)
}

func (h *AuthHandler) setRefreshTokenCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     RefreshTokenCookieName,
		Value:    token,
		Path:     "/api/v1/auth",
		Expires:  time.Now().Add(30 * 24 * time.Hour),
		MaxAge:   30 * 24 * 3600,
		HttpOnly: true,
		Secure:   h.isProduction,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *AuthHandler) clearRefreshTokenCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     RefreshTokenCookieName,
		Value:    "",
		Path:     "/api/v1/auth",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.isProduction,
		SameSite: http.SameSiteLaxMode,
	})
}

// ContextKey is a typed key for context value propagation.
type ContextKey string

const ContextKeyUserID ContextKey = "userId"
