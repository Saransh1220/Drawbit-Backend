package interfaces

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/architecture/application"
	"github.com/drawbit/backend/internal/modules/architecture/domain"
	authHTTP "github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/go-chi/chi/v5"
)

type stubRepo struct {
	components map[string]domain.ComponentWithStrokes
	revisions  map[string]domain.ComponentWithStrokes
	adminID    string
}

func newStubRepo() *stubRepo {
	hash, _ := domain.CanonicalSketchHash(domain.Sketch{{{7, 27}, {93, 26}}})
	now := time.Now().UTC()
	item := domain.ComponentWithStrokes{
		Component: domain.Component{
			Slug: "redis-cache", Label: "Redis Cache", Description: "In-memory data store",
			Category: "Storage", Provider: "database", Kind: "node",
			Keywords: []string{"redis"}, Aliases: []string{}, DefaultWidth: 160, DefaultHeight: 124,
			Status: "active", Featured: true, LatestRevision: 1, CreatedAt: now, UpdatedAt: now,
		},
		Revision: 1, Strokes: domain.Sketch{{{7, 27}, {93, 26}}}, ContentHash: hash, PublishedAt: now,
	}
	return &stubRepo{
		adminID:    "admin-1",
		components: map[string]domain.ComponentWithStrokes{"redis-cache": item},
		revisions:  map[string]domain.ComponentWithStrokes{"redis-cache@1": item},
	}
}

func (s *stubRepo) ListComponents(_ context.Context, includeDeprecated bool) ([]domain.Component, error) {
	out := make([]domain.Component, 0)
	for _, c := range s.components {
		if includeDeprecated || c.Status == domain.StatusActive {
			out = append(out, c.Component)
		}
	}
	return out, nil
}
func (s *stubRepo) ListComponentsWithStrokes(_ context.Context, includeDeprecated bool) ([]domain.ComponentWithStrokes, error) {
	out := make([]domain.ComponentWithStrokes, 0)
	for _, c := range s.components {
		if includeDeprecated || c.Status == domain.StatusActive {
			out = append(out, c)
		}
	}
	return out, nil
}
func (s *stubRepo) GetComponentLatest(_ context.Context, slug string) (*domain.ComponentWithStrokes, error) {
	c, ok := s.components[slug]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &c, nil
}
func (s *stubRepo) GetComponentRevision(_ context.Context, slug string, rev int) (*domain.ComponentWithStrokes, error) {
	key := domain.ComponentRef{Slug: slug, Revision: rev}.CanonicalKey()
	c, ok := s.revisions[key]
	if !ok {
		return nil, domain.ErrRevisionNotFound
	}
	return &c, nil
}
func (s *stubRepo) GetComponentBatch(_ context.Context, refs []domain.ComponentRef) (map[string]domain.ComponentWithStrokes, []string, error) {
	resolved := map[string]domain.ComponentWithStrokes{}
	missing := []string{}
	for _, ref := range refs {
		key := ref.CanonicalKey()
		if c, ok := s.revisions[key]; ok && ref.Revision > 0 {
			resolved[key] = c
		} else if c, ok := s.components[ref.Slug]; ok && ref.Revision == 0 {
			resolved[key] = c
		} else {
			missing = append(missing, key)
		}
	}
	return resolved, missing, nil
}
func (s *stubRepo) CreateComponent(_ context.Context, actorID string, input domain.CreateComponentInput, hash string) (*domain.ComponentWithStrokes, error) {
	if actorID != s.adminID {
		return nil, domain.ErrForbidden
	}
	if _, exists := s.components[input.Slug]; exists {
		return nil, domain.ErrConflict
	}
	item := domain.ComponentWithStrokes{
		Component: domain.Component{
			Slug: input.Slug, Label: input.Label, Description: input.Description,
			Category: input.Category, Provider: input.Provider, Kind: input.Kind,
			Keywords: input.Keywords, Aliases: input.Aliases,
			DefaultWidth: input.DefaultWidth, DefaultHeight: input.DefaultHeight,
			Status: "active", Featured: input.Featured, LatestRevision: 1,
		},
		Revision: 1, Strokes: input.Strokes, ContentHash: hash,
	}
	s.components[input.Slug] = item
	s.revisions[input.Slug+"@1"] = item
	return &item, nil
}
func (s *stubRepo) PublishRevision(_ context.Context, actorID string, slug string, strokes domain.Sketch, hash string) (*domain.ComponentWithStrokes, error) {
	if actorID != s.adminID {
		return nil, domain.ErrForbidden
	}
	c, ok := s.components[slug]
	if !ok {
		return nil, domain.ErrNotFound
	}
	c.LatestRevision++
	c.Revision = c.LatestRevision
	c.Strokes = strokes
	c.ContentHash = hash
	s.components[slug] = c
	s.revisions[domain.ComponentRef{Slug: slug, Revision: c.Revision}.CanonicalKey()] = c
	return &c, nil
}
func (s *stubRepo) UpdateComponent(_ context.Context, actorID string, slug string, input domain.UpdateComponentInput) (*domain.Component, error) {
	if actorID != s.adminID {
		return nil, domain.ErrForbidden
	}
	c, ok := s.components[slug]
	if !ok {
		return nil, domain.ErrNotFound
	}
	if input.Label != nil {
		c.Label = *input.Label
	}
	if input.Status != nil {
		c.Status = *input.Status
	}
	s.components[slug] = c
	return &c.Component, nil
}
func (s *stubRepo) ExportAll(_ context.Context) ([]domain.PackComponent, error) { return nil, nil }
func (s *stubRepo) SyncPackComponent(_ context.Context, _ domain.PackComponent, _ bool) (domain.SyncComponentResult, error) {
	return domain.SyncComponentResult{}, nil
}

func TestArchitectureHandlerEdgeCases(t *testing.T) {
	repo := newStubRepo()
	handler := NewHandler(application.NewService(repo))
	router := chi.NewRouter()
	handler.RegisterRoutes(router, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			actor := r.Header.Get("X-Actor")
			if actor == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), authHTTP.ContextKeyUserID, actor)))
		})
	})

	call := func(method, target, actor, contentType, body string, headers ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		if actor != "" {
			req.Header.Set("X-Actor", actor)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	// Manifest without strokes + ETag 304
	wMeta := call("GET", "/architecture/components", "", "", "")
	if wMeta.Code != http.StatusOK || wMeta.Header().Get("ETag") == "" {
		t.Fatalf("meta manifest failed: %d %s", wMeta.Code, wMeta.Body.String())
	}
	if call("GET", "/architecture/components", "", "", "", "If-None-Match", wMeta.Header().Get("ETag")).Code != http.StatusNotModified {
		t.Fatal("expected 304 on meta manifest")
	}
	// Manifest with strokes + ETag 304
	w := call("GET", "/architecture/components?include=strokes", "", "", "")
	if w.Code != http.StatusOK || w.Header().Get("ETag") == "" {
		t.Fatalf("manifest failed: %d %s", w.Code, w.Body.String())
	}
	etag := w.Header().Get("ETag")
	w304 := call("GET", "/architecture/components?include=strokes", "", "", "", "If-None-Match", "W/"+etag)
	if w304.Code != http.StatusNotModified {
		t.Fatalf("expected 304, got %d", w304.Code)
	}

	// Bundle route must not be shadowed by /{slug}, and immutable header only when all pinned and found
	wb := call("GET", "/architecture/components/bundle?refs=redis-cache@1", "", "", "")
	if wb.Code != http.StatusOK || !strings.Contains(wb.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected immutable bundle, got %d cc=%s body=%s", wb.Code, wb.Header().Get("Cache-Control"), wb.Body.String())
	}
	wbMissing := call("GET", "/architecture/components/bundle?refs=redis-cache@1,missing-item@2", "", "", "")
	if wbMissing.Code != http.StatusOK || wbMissing.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("expected no-cache when missing refs present, got %d cc=%s", wbMissing.Code, wbMissing.Header().Get("Cache-Control"))
	}

	// 404 wording has no duplicate "not found"
	w404 := call("GET", "/architecture/components/does-not-exist", "", "", "")
	if w404.Code != http.StatusNotFound || strings.Count(strings.ToLower(w404.Body.String()), "not found") != 1 {
		t.Fatalf("unexpected 404: %d %s", w404.Code, w404.Body.String())
	}

	// Invalid Content-Type -> 415
	w415 := call("POST", "/architecture/components", "admin-1", "text/plain", "{}")
	if w415.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415, got %d", w415.Code)
	}

	// Oversized body -> 400
	wHuge := call("POST", "/architecture/components/redis-cache/revisions", "admin-1", "application/json", `{"strokes":[[[1,2],[3,4]]],"pad":"`+strings.Repeat("x", domain.MaxJSONRequestBytes+100)+`"}`)
	if wHuge.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 oversized, got %d", wHuge.Code)
	}

	// Duplicate slug -> 409
	wDup := call("POST", "/architecture/components", "admin-1", "application/json", `{"slug":"redis-cache","label":"Redis","category":"Storage","provider":"database","strokes":[[[1,2],[3,4]]]}`)
	if wDup.Code != http.StatusConflict {
		t.Fatalf("expected 409 conflict, got %d %s", wDup.Code, wDup.Body.String())
	}

	// Create + publish + patch + authz
	if wUnauth := call("POST", "/architecture/components", "", "application/json", `{}`); wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", wUnauth.Code)
	}
	if wForbid := call("POST", "/architecture/components", "member-1", "application/json", `{"slug":"postgresql","label":"PostgreSQL","category":"Storage","provider":"database","strokes":[[[1,2],[3,4]]]}`); wForbid.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", wForbid.Code)
	}
	wCreate := call("POST", "/architecture/components", "admin-1", "application/json", `{"slug":"postgresql","label":"PostgreSQL","category":"Storage","provider":"database","strokes":[[[1,2],[3,4]]]}`)
	if wCreate.Code != http.StatusCreated || wCreate.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 201 no-store, got %d %s", wCreate.Code, wCreate.Body.String())
	}
	wPub := call("POST", "/architecture/components/postgresql/revisions", "admin-1", "application/json", `{"strokes":[[[5,6],[9,10]]]}`)
	if wPub.Code != http.StatusCreated {
		t.Fatalf("expected 201 publish, got %d %s", wPub.Code, wPub.Body.String())
	}
	var env struct {
		Data struct {
			Revision int `json:"revision"`
		} `json:"data"`
	}
	_ = json.Unmarshal(wPub.Body.Bytes(), &env)
	if env.Data.Revision != 2 {
		t.Fatalf("expected revision 2, got %d", env.Data.Revision)
	}
	wPatch := call("PATCH", "/architecture/components/postgresql", "admin-1", "application/json", `{"status":"deprecated"}`)
	if wPatch.Code != http.StatusOK {
		t.Fatalf("expected 200 patch, got %d %s", wPatch.Code, wPatch.Body.String())
	}
	wRev1 := call("GET", "/architecture/components/postgresql/revisions/1", "", "", "")
	if wRev1.Code != http.StatusOK || !strings.Contains(wRev1.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("deprecated component revision must stay readable & immutable: %d %s", wRev1.Code, wRev1.Body.String())
	}
	// Leading zero revision rejected
	if wBadRev := call("GET", "/architecture/components/redis-cache/revisions/01", "", "", ""); wBadRev.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on leading zero revision, got %d", wBadRev.Code)
	}
	// Missing revision + latest read + trailing JSON
	if wMissRev := call("GET", "/architecture/components/redis-cache/revisions/99", "", "", ""); wMissRev.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on missing revision, got %d", wMissRev.Code)
	}
	wLatest := call("GET", "/architecture/components/redis-cache", "", "", "")
	if wLatest.Code != http.StatusOK || call("GET", "/architecture/components/redis-cache", "", "", "", "If-None-Match", "*").Code != http.StatusNotModified {
		t.Fatalf("expected 200 then 304 *, got %d", wLatest.Code)
	}
	if wTrailing := call("POST", "/architecture/components/redis-cache/revisions", "admin-1", "application/json", `{"strokes":[[[1,2],[3,4]]]} {}`); wTrailing.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 trailing json, got %d", wTrailing.Code)
	}
	if wBadUpdate := call("PATCH", "/architecture/components/redis-cache", "admin-1", "application/json", `{}`); wBadUpdate.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 empty patch, got %d", wBadUpdate.Code)
	}
}
