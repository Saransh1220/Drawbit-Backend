package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/auth/application"
	"github.com/drawbit/backend/internal/modules/auth/domain"
	"github.com/drawbit/backend/internal/modules/auth/interfaces"
)

func TestAuthMiddleware_RequireAuth(t *testing.T) {
	tokenSvc := application.NewTokenService("test-secret-middleware", "test", 15*time.Minute, 24*time.Hour)
	mw := NewAuthMiddleware(tokenSvc)

	user := &domain.User{
		ID:               "usr_mw_test",
		IsAnonymous:      false,
		SubscriptionTier: domain.TierFree,
	}
	validToken, _, _ := tokenSvc.GenerateAccessToken(user)

	tests := []struct {
		name           string
		authHeader     string
		expectedStatus int
		expectUserID   bool
	}{
		{
			name:           "Missing Auth Header",
			authHeader:     "",
			expectedStatus: http.StatusUnauthorized,
			expectUserID:   false,
		},
		{
			name:           "Invalid Token",
			authHeader:     "Bearer invalid.token.value",
			expectedStatus: http.StatusUnauthorized,
			expectUserID:   false,
		},
		{
			name:           "Valid Bearer Token",
			authHeader:     "Bearer " + validToken,
			expectedStatus: http.StatusOK,
			expectUserID:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handlerCalled := false
			testHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handlerCalled = true
				uid, _ := r.Context().Value(interfaces.ContextKeyUserID).(string)
				if tt.expectUserID && uid != user.ID {
					t.Errorf("expected userID %s, got %s", user.ID, uid)
				}
				w.WriteHeader(http.StatusOK)
			})

			req := httptest.NewRequest(http.MethodGet, "/protected", nil)
			if tt.authHeader != "" {
				req.Header.Set("Authorization", tt.authHeader)
			}
			rec := httptest.NewRecorder()

			mw.RequireAuth(testHandler).ServeHTTP(rec, req)

			if rec.Code != tt.expectedStatus {
				t.Errorf("expected status %d, got %d", tt.expectedStatus, rec.Code)
			}
			if tt.expectedStatus == http.StatusOK && !handlerCalled {
				t.Error("expected downstream handler to be called")
			}
		})
	}
}
