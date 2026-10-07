// Package index builds and maintains the catalog of the user's existing
// document archive, used as grounding context for suggestions.
package index

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"docifier/internal/extract"
	"docifier/internal/ocr"
	"docifier/internal/ollama"
	"docifier/internal/store"
	"docifier/internal/vec"
)

// Sync walks archiveRoot and indexes every file: files not yet in the
// catalog, and files already there with only a "path" embedding (see
// below), are (re-)embedded. Content embeddings — from OCR'd text, via
// extract.ExtractText — are tried first, since they let the retrieval that
// grounds filing suggestions compare documents by what they actually say
// rather than by how they happened to get named. A file that can't be
// OCR'd (not a PDF, OCR failure, no extractable text) falls back to a
// cheap "structural" embedding derived from its path and filename alone,
// which still carries some signal since a well-organized archive's paths
// already encode its taxonomy. A later Sync run will retry any entry still
// stuck on the structural fallback, so content embeddings fill in over
// time without a separate backfill tool.
func Sync(ctx context.Context, db *store.DB, client *ollama.Client, ocrClient *ocr.Client, embedModel string, maxPages int, dpi float64, archiveRoot string, progress func(done, total int)) (added int, err error) {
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

		source, exists, err := db.CatalogEmbeddingSource(path)
		if err != nil {
			return added, fmt.Errorf("check catalog: %w", err)
		}
		if exists && source == "content" {
			continue
		}

		rel, err := filepath.Rel(archiveRoot, path)
		if err != nil {
			rel = path
		}
		dir := filepath.Dir(rel)
		filename := filepath.Base(rel)

		entry := store.CatalogEntry{Path: path, Dir: dir, Filename: filename}

		text, _, extractErr := extract.ExtractText(ctx, ocrClient, path, maxPages, dpi)
		if extractErr != nil || strings.TrimSpace(text) == "" {
			if extractErr != nil {
				log.Printf("index: extract text for %s: %v (falling back to path embedding)", rel, extractErr)
			}
			embedding, err := client.Embed(ctx, embedModel, structuralText(dir, filename))
			if err != nil {
				return added, fmt.Errorf("embed %s: %w", rel, err)
			}
			entry.Embedding = vec.Encode(embedding)
			entry.EmbeddingSource = "path"
		} else {
			embedding, err := client.Embed(ctx, embedModel, text)
			if err != nil {
				return added, fmt.Errorf("embed %s: %w", rel, err)
			}
			entry.ContentText = text
			entry.Embedding = vec.Encode(embedding)
			entry.EmbeddingSource = "content"
		}

		if err := db.InsertCatalogEntry(entry); err != nil {
			return added, fmt.Errorf("insert catalog entry %s: %w", rel, err)
		}
		if !exists {
			added++
		}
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
