package architecture

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSketchBounds(t *testing.T) {
	for _, draft := range []sketch{nil, {{{5, 8}}}, {{{5, 8}, {101, 7}}}, {{{5}, {9, 7}}}} {
		if validSketch(draft) {
			t.Fatalf("invalid draft passed: %v", draft)
		}
	}
	if !validSketch(sketch{{{6, 8}, {42, 22}}}) {
		t.Fatal("valid draft rejected")
	}
}

func TestRedisCatalogPersistenceAndPermission(t *testing.T) {
	url := os.Getenv("DRAWBIT_TEST_DATABASE_URL")
	if url == "" || testing.Short() {
		t.Skip("requires migrated test database")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	admin, member := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, "INSERT INTO users(id,is_admin) VALUES($1,true),($2,false)", admin, member); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DELETE FROM users WHERE id IN ($1,$2)", admin, member)
	router := chi.NewRouter()
	Register(router, pool, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			actor := r.Header.Get("X-Fixture-Actor")
			if actor == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), interfaces.ContextKeyUserID, actor)))
		})
	})
	req := func(method, path, actor, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("X-Fixture-Actor", actor)
		router.ServeHTTP(w, r)
		return w
	}
	const route = "/architecture/redis-cache"
	old := req("GET", route+"/1", "", "")
	if old.Code != 200 || !strings.Contains(old.Header().Get("Cache-Control"), "immutable") {
		t.Fatal(old.Code, old.Body.String())
	}
	for actor, status := range map[string]int{"": 401, member: 403} {
		if w := req("POST", route, actor, "{}"); w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if w := req("POST", route, admin, "{\"strokes\":[[[1,3],[200,9]]]}"); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	w := req("POST", route, admin, "{\"strokes\":[[[1,3],[7,9]]]}")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	defer pool.Exec(context.Background(), "DELETE FROM redis_icon_revisions WHERE published_by=$1", admin)
	if latest := req("GET", route, "", ""); latest.Code != 200 || latest.Body.String() != w.Body.String() {
		t.Fatal(latest.Code, latest.Body.String())
	}
	if again := req("GET", route+"/1", "", ""); again.Body.String() != old.Body.String() {
		t.Fatal("previous icon revision changed")
	}
}
