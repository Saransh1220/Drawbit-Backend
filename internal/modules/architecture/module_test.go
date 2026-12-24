package architecture

import (
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestNewModuleAndRegisterRoutes(t *testing.T) {
	mod := NewModule(nil)
	if mod == nil || mod.Service == nil || mod.Handler == nil {
		t.Fatal("expected initialized module")
	}
	r := chi.NewRouter()
	mod.RegisterRoutes(r, func(next http.Handler) http.Handler { return next })
	if len(r.Routes()) == 0 {
		t.Fatal("expected registered routes")
	}
}
