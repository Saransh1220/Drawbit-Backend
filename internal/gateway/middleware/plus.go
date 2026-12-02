package middleware

import (
	"context"
	"net/http"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	authHTTP "github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/pkg/response"
)

type CanvasAccountReader interface {
	ReadCanvasAccount(context.Context, string) (*auth.User, error)
}

func RequireCanvasPlus(reader CanvasAccountReader) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, _ := r.Context().Value(authHTTP.ContextKeyUserID).(string)
			if id == "" {
				response.Error(w, application.CheckEntitlement(nil, nil))
				return
			}
			account, err := reader.ReadCanvasAccount(r.Context(), id)
			if err = application.CheckEntitlement(account, err); err != nil {
				response.Error(w, err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
