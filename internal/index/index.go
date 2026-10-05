// Package index builds and maintains the catalog of the user's existing
// document archive, used as grounding context for suggestions.
package index

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"docifier/internal/ollama"
	"docifier/internal/store"
	"docifier/internal/vec"
)

// Sync walks archiveRoot and adds any files not yet in the catalog. New
// entries get a "structural" embedding derived from their path and filename
// alone — cheap, always available, and often enough signal on its own since
// a well-organized archive's paths already encode its taxonomy. Content
// embeddings (from OCR'd text) can enrich individual entries later without
// requiring a full re-crawl.
func Sync(ctx context.Context, db *store.DB, client *ollama.Client, embedModel, archiveRoot string, progress func(done, total int)) (added int, err error) {
	var paths []string
	err = filepath.WalkDir(archiveRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		paths = append(paths, path)
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("walk archive: %w", err)
	}

	for i, path := range paths {
		if progress != nil {
			progress(i+1, len(paths))
		}

		exists, err := db.CatalogHasPath(path)
		if err != nil {
			return added, fmt.Errorf("check catalog: %w", err)
		}
		if exists {
			continue
		}

		rel, err := filepath.Rel(archiveRoot, path)
		if err != nil {
			rel = path
		}
		dir := filepath.Dir(rel)
		filename := filepath.Base(rel)

		embedding, err := client.Embed(ctx, embedModel, structuralText(dir, filename))
		if err != nil {
			return added, fmt.Errorf("embed %s: %w", rel, err)
		}

		if err := db.InsertCatalogEntry(store.CatalogEntry{
			Path:            path,
			Dir:             dir,
			Filename:        filename,
			Embedding:       vec.Encode(embedding),
			EmbeddingSource: "path",
		}); err != nil {
			return added, fmt.Errorf("insert catalog entry %s: %w", rel, err)
		}
		added++
	}

	return added, nil
}

// structuralText turns a path into natural-language-ish text so the
// embedding model has word boundaries to work with instead of raw separators.
func structuralText(dir, filename string) string {
	clean := func(s string) string {
		s = strings.ReplaceAll(s, "/", " ")
		s = strings.ReplaceAll(s, "_", " ")
		s = strings.ReplaceAll(s, "-", " ")
		s = strings.ReplaceAll(s, ".", " ")
		return s
	}
	return clean(dir) + " " + clean(filename)
}
