package application

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/drawbit/backend/internal/modules/architecture/domain"
)

// ReadPackDir reads, validates, and returns all component pack files under dir.
// Rejects symlinks, traversal paths, oversized files, unknown JSON fields, duplicate slugs,
// and mismatched filenames.
func ReadPackDir(dir string) ([]domain.PackComponent, error) {
	absRoot, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve pack dir: %w", err)
	}
	rootInfo, err := os.Lstat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("stat pack dir: %w", err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return nil, fmt.Errorf("pack dir must be a real directory")
	}

	var files []string
	err = filepath.WalkDir(absRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlinks are not allowed in pack directory: %s", entry.Name())
		}
		if entry.IsDir() {
			return nil
		}
		if filepath.Ext(entry.Name()) != ".json" {
			return nil
		}
		absFile, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(absRoot, absFile)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("pack file escapes root directory: %s", entry.Name())
		}
		files = append(files, absFile)
		if len(files) > domain.MaxPackFiles {
			return fmt.Errorf("pack directory exceeds %d files", domain.MaxPackFiles)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)

	seenSlugs := make(map[string]string, len(files))
	packs := make([]domain.PackComponent, 0, len(files))
	for _, filePath := range files {
		info, err := os.Lstat(filePath)
		if err != nil {
			return nil, err
		}
		if info.Size() > domain.MaxPackFileBytes {
			return nil, fmt.Errorf("pack file exceeds %d bytes: %s", domain.MaxPackFileBytes, filepath.Base(filePath))
		}
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return nil, err
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		var pack domain.PackComponent
		if err := decoder.Decode(&pack); err != nil {
			return nil, fmt.Errorf("decode %s: %w", filepath.Base(filePath), err)
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return nil, fmt.Errorf("trailing data in %s", filepath.Base(filePath))
		}
		validated, err := domain.ValidatePackComponent(pack)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(filePath), err)
		}
		expectedFile := validated.Slug + ".json"
		if filepath.Base(filePath) != expectedFile {
			return nil, fmt.Errorf("pack file %s must be named %s", filepath.Base(filePath), expectedFile)
		}
		if prev, exists := seenSlugs[validated.Slug]; exists {
			return nil, fmt.Errorf("duplicate slug %s in %s and %s", validated.Slug, prev, filepath.Base(filePath))
		}
		seenSlugs[validated.Slug] = filepath.Base(filePath)
		packs = append(packs, validated)
	}

	sort.Slice(packs, func(i, j int) bool {
		return packs[i].Slug < packs[j].Slug
	})
	return packs, nil
}

// WritePackDir writes validated component packs as deterministic JSON files under
// <dir>/<lowercase-category>/<slug>.json.
func WritePackDir(dir string, packs []domain.PackComponent) error {
	absRoot, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve output dir: %w", err)
	}
	if err := os.MkdirAll(absRoot, 0o755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}

	sorted := append([]domain.PackComponent(nil), packs...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Slug < sorted[j].Slug
	})

	for _, rawPack := range sorted {
		pack, err := domain.ValidatePackComponent(rawPack)
		if err != nil {
			return err
		}
		categoryDir := strings.ToLower(pack.Category)
		targetDir := filepath.Join(absRoot, categoryDir)
		targetFile := filepath.Join(targetDir, pack.Slug+".json")
		rel, err := filepath.Rel(absRoot, targetFile)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe output path for %s", pack.Slug)
		}
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			return err
		}
		encoded, err := json.MarshalIndent(pack, "", "  ")
		if err != nil {
			return err
		}
		encoded = append(encoded, '\n')
		tmpFile := targetFile + ".tmp"
		if err := os.WriteFile(tmpFile, encoded, 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmpFile, targetFile); err != nil {
			_ = os.Remove(tmpFile)
			return err
		}
	}
	return nil
}
