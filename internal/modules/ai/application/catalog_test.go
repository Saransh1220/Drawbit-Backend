package application

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
)

type stubCatalogProvider struct {
	entries []CatalogEntry
	err     error
	calls   int
}

func (s *stubCatalogProvider) ListActiveCatalog(context.Context) ([]CatalogEntry, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return s.entries, nil
}

func TestCatalogIndex_ResolvesSlugsAndUniqueAliasesOnly(t *testing.T) {
	idx := buildCatalogIndex([]CatalogEntry{
		{Slug: "cdn-edge", Category: "Networking", Aliases: []string{"cdn", "edge", "dns"}},
		{Slug: "serverless", Category: "Infrastructure", Aliases: []string{"lambda", "faas"}},
		{Slug: "object-storage", Category: "Storage", Aliases: []string{"s3", "bucket"}},
		{Slug: "database", Category: "Storage", Aliases: []string{"db", "sql-db", "rds"}},
		{Slug: "microservice", Category: "Infrastructure", Aliases: []string{"service"}},
		{Slug: "api-server", Category: "Infrastructure", Aliases: []string{"service", "backend"}},
		{Slug: "dynamodb", Category: "Storage", Aliases: []string{"dynamo", "ddb"}},
		{Slug: "nosql-db", Category: "Storage", Aliases: []string{"dynamodb", "document-db"}},
	})
	if idx == nil {
		t.Fatal("expected catalog index")
	}

	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"dynamodb", "dynamodb", true},
		{"cdn", "cdn-edge", true},
		{"CDN@2", "cdn-edge", true},
		{"lambda", "serverless", true},
		{"s3", "object-storage", true},
		{"db", "database", true},
		{"rds", "database", true},
		{"service", "", false},
		{"bundle", "", false},
		{"nonexistent", "", false},
	}
	for _, tc := range cases {
		got, ok := idx.Resolve(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("Resolve(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}

	summary := idx.PromptSummary()
	if !strings.Contains(summary, "cdn-edge(cdn,edge)") || !strings.Contains(summary, "database(db,sql-db)") {
		t.Fatalf("unexpected summary: %s", summary)
	}
	if strings.Contains(summary, "(service)") {
		t.Fatalf("ambiguous alias must not appear in summary: %s", summary)
	}
}

func TestCanonicalizeNibComponents_RewritesAliasesAndClearsUnknowns(t *testing.T) {
	idx := buildCatalogIndex([]CatalogEntry{
		{Slug: "cdn-edge", Category: "Networking", Aliases: []string{"cdn"}},
		{Slug: "serverless", Category: "Infrastructure", Aliases: []string{"lambda"}},
	})
	nib := &domain.NibResult{
		Steps: []domain.NibStep{
			{Kind: "node", ID: "n1", ComponentID: "cdn"},
			{Kind: "node", ID: "n2", ComponentID: "lambda"},
			{Kind: "node", ID: "n3", ComponentID: "unknown-x"},
		},
		Ops: []domain.NibOperation{
			{Kind: "node", ID: "n1", ComponentID: "cdn"},
			{Kind: "node", ID: "n2", ComponentID: "lambda"},
			{Kind: "node", ID: "n3", ComponentID: "unknown-x"},
		},
	}

	stats := canonicalizeNibComponents(nib, idx)
	if nib.Ops[0].ComponentID != "cdn-edge" || nib.Ops[1].ComponentID != "serverless" || nib.Ops[2].ComponentID != "" {
		t.Fatalf("unexpected operations: %+v", nib.Ops)
	}
	if nib.Steps[0].ComponentID != "cdn-edge" || nib.Steps[2].ComponentID != "" {
		t.Fatalf("unexpected steps: %+v", nib.Steps)
	}
	if stats.RequestedCount != 3 || len(stats.Resolved) != 2 || len(stats.Missed) != 1 || stats.Missed[0] != "unknown-x" {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestCatalogCache_CachesAndFallsBackOnError(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	provider := &stubCatalogProvider{
		entries: []CatalogEntry{{Slug: "redis-cache", Category: "Storage"}},
	}
	cache := newCatalogCache(provider, func() time.Time { return now })

	if idx := cache.Get(context.Background()); idx == nil {
		t.Fatal("expected initial index")
	}
	if idx := cache.Get(context.Background()); idx == nil || provider.calls != 1 {
		t.Fatalf("expected cached read, calls=%d", provider.calls)
	}

	now = now.Add(catalogCacheTTL + time.Second)
	provider.err = errors.New("db down")
	if idx := cache.Get(context.Background()); idx == nil {
		t.Fatal("expected stale cached index on transient error")
	}
	if _, ok := cache.Get(context.Background()).Resolve("redis-cache"); !ok {
		t.Fatal("expected stale index to still resolve redis-cache")
	}
}
