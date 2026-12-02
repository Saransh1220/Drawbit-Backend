package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	auth "github.com/drawbit/backend/internal/modules/auth/domain"
	authHTTP "github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/drawbit/backend/internal/modules/canvas/application"
)

type canvasReader func(context.Context, string) (*auth.User, error)

func (f canvasReader) ReadCanvasAccount(ctx context.Context, id string) (*auth.User, error) {
	return f(ctx, id)
}

func TestCanvasPlusUsesFreshAccount(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tier   auth.SubscriptionTier
		status auth.SubscriptionStatus
		guest  bool
		lookup error
		code   int
	}{
		{"active", auth.TierPlus, auth.StatusActive, false, nil, 204},
		{"trial", auth.TierPlus, auth.StatusTrialing, false, nil, 204},
		{"guest", auth.TierPlus, auth.StatusActive, true, nil, 402},
		{"free", auth.TierFree, auth.StatusActive, false, nil, 402},
		{"team", auth.TierTeam, auth.StatusActive, false, nil, 402},
		{"past due", auth.TierPlus, auth.StatusPastDue, false, nil, 402},
		{"on hold", auth.TierPlus, auth.StatusOnHold, false, nil, 402},
		{"canceled", auth.TierPlus, auth.StatusCanceled, false, nil, 402},
		{"deleted", "", "", false, application.ErrMissing, 401},
		{"lookup failed", "", "", false, errors.New("private database detail"), 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			ctx := context.WithValue(r.Context(), authHTTP.ContextKeyUserID, "owner")
			ctx = context.WithValue(ctx, ContextKeyUserTier, auth.TierPlus)
			next := RequireCanvasPlus(canvasReader(func(_ context.Context, id string) (*auth.User, error) {
				if id != "owner" {
					t.Fatalf("unexpected account: %s", id)
				}
				return &auth.User{SubscriptionTier: tc.tier, SubscriptionStatus: tc.status, IsAnonymous: tc.guest}, tc.lookup
			}))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
			out := httptest.NewRecorder()
			next.ServeHTTP(out, r.WithContext(ctx))
			if out.Code != tc.code {
				t.Fatalf("got %d, want %d", out.Code, tc.code)
			}
		})
	}
	next := RequireCanvasPlus(canvasReader(func(context.Context, string) (*auth.User, error) {
		t.Fatal("unauthenticated account reached database")
		return nil, nil
	}))(http.NotFoundHandler())
	out := httptest.NewRecorder()
	next.ServeHTTP(out, httptest.NewRequest("GET", "/", nil))
	if out.Code != 401 {
		t.Fatal(out.Code)
	}
}
