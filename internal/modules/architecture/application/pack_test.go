package application

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/drawbit/backend/internal/modules/architecture/domain"
)

func TestWriteAndReadPackDir(t *testing.T) {
	dir := t.TempDir()
	hash, err := domain.CanonicalSketchHash(domain.Sketch{{{10, 10}, {80, 60}}})
	if err != nil {
		t.Fatal(err)
	}
	packs := []domain.PackComponent{
		{
			Slug:          "redis-cache",
			Label:         "Redis Cache",
			Description:   "In-memory data store",
			Category:      "Storage",
			Provider:      "database",
			Kind:          "node",
			Keywords:      []string{"redis", "cache"},
			Aliases:       []string{"kv"},
			DefaultWidth:  160,
			DefaultHeight: 124,
			Status:        domain.StatusActive,
			Featured:      true,
			Revisions: []domain.PackRevision{
				{Revision: 1, ContentHash: hash, Strokes: domain.Sketch{{{10, 10}, {80, 60}}}},
			},
		},
	}

	if err := WritePackDir(dir, packs); err != nil {
		t.Fatalf("write pack dir: %v", err)
	}
	loaded, err := ReadPackDir(dir)
	if err != nil {
		t.Fatalf("read pack dir: %v", err)
	}
	if len(loaded) != 1 || loaded[0].Slug != "redis-cache" || loaded[0].Revisions[0].ContentHash != hash {
		t.Fatalf("unexpected loaded pack: %+v", loaded)
	}

	// Wrong filename must fail
	wrongPath := filepath.Join(dir, "storage", "wrong-name.json")
	raw, _ := os.ReadFile(filepath.Join(dir, "storage", "redis-cache.json"))
	if err := os.WriteFile(wrongPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPackDir(dir); err == nil {
		t.Fatal("expected mismatched filename to fail")
	}
	_ = os.Remove(wrongPath)

	// Duplicate slug across category dirs must fail
	dupDir := filepath.Join(dir, "cloud")
	if err := os.MkdirAll(dupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dupDir, "redis-cache.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPackDir(dir); err == nil {
		t.Fatal("expected duplicate slug across files to fail")
	}
	_ = os.Remove(filepath.Join(dupDir, "redis-cache.json"))

	// Unknown JSON field must fail
	badJSON := strings.Replace(string(raw), `"featured": true`, `"featured": true, "rogue": 1`, 1)
	if err := os.WriteFile(filepath.Join(dir, "storage", "redis-cache.json"), []byte(badJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPackDir(dir); err == nil {
		t.Fatal("expected unknown JSON field to fail")
	}

	// Oversized file must fail
	huge := filepath.Join(dir, "storage", "huge.json")
	if err := os.WriteFile(huge, []byte(strings.Repeat(" ", domain.MaxPackFileBytes+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPackDir(dir); err == nil {
		t.Fatal("expected oversized pack file to fail")
	}
}
