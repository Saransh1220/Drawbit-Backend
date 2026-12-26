package application

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
)

const (
	catalogCacheTTL        = 30 * time.Second
	maxLoggedComponentRefs = 24
)

var catalogSlugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// CatalogEntry is a minimal read-only projection of an active architecture icon.
type CatalogEntry struct {
	Slug     string
	Label    string
	Category string
	Aliases  []string
}

// CatalogProvider exposes active architecture components to Nib without coupling ai to architecture internals.
type CatalogProvider interface {
	ListActiveCatalog(ctx context.Context) ([]CatalogEntry, error)
}

// CatalogIndex provides exact-slug and unambiguous-alias resolution plus a compact prompt listing.
type CatalogIndex struct {
	entries       []CatalogEntry
	slugs         map[string]struct{}
	uniqueAliases map[string]string
	summary       string
}

// ComponentResolutionStats captures bounded, non-PII resolution metrics for ai_generate logs.
type ComponentResolutionStats struct {
	RequestedCount int
	Resolved       []string
	Missed         []string
}

func normalizeCatalogTerm(raw string) string {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if at := strings.IndexByte(slug, '@'); at >= 0 {
		slug = slug[:at]
	}
	if len(slug) < 2 || len(slug) > 64 || slug == "bundle" || !catalogSlugPattern.MatchString(slug) {
		return ""
	}
	return slug
}

func buildCatalogIndex(rawEntries []CatalogEntry) *CatalogIndex {
	if len(rawEntries) == 0 {
		return nil
	}
	slugs := make(map[string]struct{}, len(rawEntries))
	entries := make([]CatalogEntry, 0, len(rawEntries))
	aliasOwners := make(map[string]string)
	ambiguous := make(map[string]bool)

	for _, entry := range rawEntries {
		slug := normalizeCatalogTerm(entry.Slug)
		if slug == "" {
			continue
		}
		if _, dup := slugs[slug]; dup {
			continue
		}
		slugs[slug] = struct{}{}
		cleanAliases := make([]string, 0, len(entry.Aliases))
		seenAlias := make(map[string]struct{}, len(entry.Aliases))
		for _, rawAlias := range entry.Aliases {
			alias := normalizeCatalogTerm(rawAlias)
			if alias == "" || alias == slug {
				continue
			}
			if _, dup := seenAlias[alias]; dup {
				continue
			}
			seenAlias[alias] = struct{}{}
			cleanAliases = append(cleanAliases, alias)
			if owner, exists := aliasOwners[alias]; exists && owner != slug {
				ambiguous[alias] = true
			} else {
				aliasOwners[alias] = slug
			}
		}
		category := strings.TrimSpace(entry.Category)
		if category == "" {
			category = "Other"
		}
		entries = append(entries, CatalogEntry{
			Slug:     slug,
			Label:    strings.TrimSpace(entry.Label),
			Category: category,
			Aliases:  cleanAliases,
		})
	}
	if len(entries) == 0 {
		return nil
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Category != entries[j].Category {
			return entries[i].Category < entries[j].Category
		}
		return entries[i].Slug < entries[j].Slug
	})

	uniqueAliases := make(map[string]string, len(aliasOwners))
	for alias, slug := range aliasOwners {
		if ambiguous[alias] {
			continue
		}
		if _, isSlug := slugs[alias]; isSlug {
			continue
		}
		uniqueAliases[alias] = slug
	}

	byCategory := make(map[string][]string)
	categories := make([]string, 0)
	for _, entry := range entries {
		if _, seen := byCategory[entry.Category]; !seen {
			categories = append(categories, entry.Category)
		}
		// Keep prompt compact: include up to 2 unambiguous single-token aliases per slug.
		hints := make([]string, 0, 2)
		for _, alias := range entry.Aliases {
			if uniqueAliases[alias] != entry.Slug {
				continue
			}
			hints = append(hints, alias)
			if len(hints) == 2 {
				break
			}
		}
		item := entry.Slug
		if len(hints) > 0 {
			item = entry.Slug + "(" + strings.Join(hints, ",") + ")"
		}
		byCategory[entry.Category] = append(byCategory[entry.Category], item)
	}
	sort.Strings(categories)

	var lines []string
	for _, cat := range categories {
		lines = append(lines, cat+": "+strings.Join(byCategory[cat], ", "))
	}

	return &CatalogIndex{
		entries:       entries,
		slugs:         slugs,
		uniqueAliases: uniqueAliases,
		summary:       strings.Join(lines, "\n"),
	}
}

// Resolve canonicalizes a model-supplied slug or unambiguous alias to an active primary slug.
func (idx *CatalogIndex) Resolve(raw string) (string, bool) {
	if idx == nil {
		return "", false
	}
	norm := normalizeCatalogTerm(raw)
	if norm == "" {
		return "", false
	}
	if _, ok := idx.slugs[norm]; ok {
		return norm, true
	}
	if target, ok := idx.uniqueAliases[norm]; ok {
		return target, true
	}
	return "", false
}

// PromptSummary returns a compact category-grouped list of active slugs derived from PostgreSQL.
func (idx *CatalogIndex) PromptSummary() string {
	if idx == nil {
		return ""
	}
	return idx.summary
}

func canonicalizeNibComponents(nib *domain.NibResult, idx *CatalogIndex) ComponentResolutionStats {
	var stats ComponentResolutionStats
	if nib == nil || idx == nil {
		return stats
	}
	resolvedSet := make(map[string]struct{})
	missedSet := make(map[string]struct{})
	seenRaw := make(map[string]struct{})

	rewrite := func(raw string) string {
		if raw == "" {
			return ""
		}
		if _, dup := seenRaw[raw]; !dup {
			seenRaw[raw] = struct{}{}
			stats.RequestedCount++
		}
		if canonical, ok := idx.Resolve(raw); ok {
			resolvedSet[canonical] = struct{}{}
			return canonical
		}
		missedSet[raw] = struct{}{}
		return ""
	}

	for i := range nib.Steps {
		if nib.Steps[i].Kind == "node" && nib.Steps[i].ComponentID != "" {
			nib.Steps[i].ComponentID = rewrite(nib.Steps[i].ComponentID)
		}
	}
	for i := range nib.Ops {
		if nib.Ops[i].Kind == "node" && nib.Ops[i].ComponentID != "" {
			nib.Ops[i].ComponentID = rewrite(nib.Ops[i].ComponentID)
		}
	}
	if nib.PlaygroundGraph != nil {
		for i := range nib.PlaygroundGraph.Scenario.Nodes {
			if nib.PlaygroundGraph.Scenario.Nodes[i].ComponentRef != "" {
				nib.PlaygroundGraph.Scenario.Nodes[i].ComponentRef = rewrite(nib.PlaygroundGraph.Scenario.Nodes[i].ComponentRef)
			}
		}
	}

	stats.Resolved = sortedBoundedKeys(resolvedSet, maxLoggedComponentRefs)
	stats.Missed = sortedBoundedKeys(missedSet, maxLoggedComponentRefs)
	return stats
}

func sortedBoundedKeys(set map[string]struct{}, limit int) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

type catalogCache struct {
	provider  CatalogProvider
	now       func() time.Time
	mu        sync.RWMutex
	index     *CatalogIndex
	expiresAt time.Time
}

func newCatalogCache(provider CatalogProvider, now func() time.Time) *catalogCache {
	if provider == nil {
		return nil
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &catalogCache{provider: provider, now: now}
}

func (c *catalogCache) Get(ctx context.Context) *CatalogIndex {
	if c == nil || c.provider == nil {
		return nil
	}
	now := c.now()
	c.mu.RLock()
	cached := c.index
	valid := cached != nil && now.Before(c.expiresAt)
	c.mu.RUnlock()
	if valid {
		return cached
	}

	fetchCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	entries, err := c.provider.ListActiveCatalog(fetchCtx)
	if err != nil {
		return cached
	}
	next := buildCatalogIndex(entries)
	c.mu.Lock()
	c.index = next
	c.expiresAt = now.Add(catalogCacheTTL)
	c.mu.Unlock()
	return next
}
