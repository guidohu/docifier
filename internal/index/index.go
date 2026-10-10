// Package index builds and maintains the catalog of the user's existing
// document archive, used as grounding context for suggestions.
package index

import (
	"context"
	"fmt"
	"log"
	stdpath "path"
	"strings"

	"docifier/internal/extract"
	"docifier/internal/ocr"
	"docifier/internal/ollama"
	"docifier/internal/storage"
	"docifier/internal/store"
	"docifier/internal/vec"
)

// Mode says which files a run indexes.
type Mode int

const (
	// Missing indexes files not yet in the catalog, and retries those that
	// only have a "path" embedding (see Sync).
	Missing Mode = iota
	// Full reads and embeds every file again, then forgets catalog entries
	// whose file is gone.
	Full
)

// Hooks lets the caller follow and steer a run. All of them are optional.
type Hooks struct {
	// Mode picks the files to index (default Missing).
	Mode Mode
	// Walked receives every path found in the archive, once the walk is done.
	Walked func(paths []string)
	// Progress reports how many of the files to index are done.
	Progress func(done, total int)
	// Wait is called before each file; it may block (e.g. while paused), and
	// ends the run by returning an error.
	Wait func(ctx context.Context) error
}

// Result is what a run did.
type Result struct {
	Added   int // files that were not in the catalog before
	Indexed int // files read and embedded (new ones and re-done ones)
}

// Sync walks the user's archive and indexes every file: files not yet in the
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
func Sync(ctx context.Context, db *store.DB, user string, client *ollama.Client, ocrClient *ocr.Client, embedModel string, maxPages int, dpi float64, archive storage.FS, progress func(done, total int)) (added int, err error) {
	res, err := Run(ctx, db, user, client, ocrClient, embedModel, maxPages, dpi, archive, Hooks{Progress: progress})
	return res.Added, err
}

// Run is Sync with a mode and hooks. A Full run replaces what the catalog
// holds file by file, so the catalog stays usable (and consistent if the run
// is stopped half way); only a Full run that completes drops the entries of
// files that no longer exist.
func Run(ctx context.Context, db *store.DB, user string, client *ollama.Client, ocrClient *ocr.Client, embedModel string, maxPages int, dpi float64, archive storage.FS, h Hooks) (res Result, err error) {
	paths, err := Scan(ctx, archive)
	if err != nil {
		return res, err
	}
	if h.Walked != nil {
		h.Walked(paths)
	}

	sources, err := db.CatalogSources(user)
	if err != nil {
		return res, fmt.Errorf("check catalog: %w", err)
	}
	var todo []string
	for _, rel := range paths {
		if h.Mode == Full || sources[rel] != "content" {
			todo = append(todo, rel)
		}
	}

	for i, rel := range todo {
		if h.Wait != nil {
			if err := h.Wait(ctx); err != nil {
				return res, err
			}
		}
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if h.Progress != nil {
			h.Progress(i, len(todo))
		}
		_, exists := sources[rel]

		dir := stdpath.Dir(rel)
		filename := stdpath.Base(rel)

		entry := store.CatalogEntry{Path: rel, Dir: dir, Filename: filename}

		text, extractErr := extractText(ctx, archive, rel, ocrClient, maxPages, dpi)
		if extractErr != nil || strings.TrimSpace(text) == "" {
			if extractErr != nil {
				if err := ctx.Err(); err != nil {
					return res, err
				}
				log.Printf("index: extract text for %s: %v (falling back to path embedding)", rel, extractErr)
			}
			embedding, err := client.Embed(ctx, embedModel, structuralText(dir, filename))
			if err != nil {
				return res, fmt.Errorf("embed %s: %w", rel, err)
			}
			entry.Embedding = vec.Encode(embedding)
			entry.EmbeddingSource = "path"
		} else {
			embedding, err := client.Embed(ctx, embedModel, text)
			if err != nil {
				return res, fmt.Errorf("embed %s: %w", rel, err)
			}
			entry.ContentText = text
			entry.Embedding = vec.Encode(embedding)
			entry.EmbeddingSource = "content"
		}

		if err := db.InsertCatalogEntry(user, entry); err != nil {
			return res, fmt.Errorf("insert catalog entry %s: %w", rel, err)
		}
		res.Indexed++
		if !exists {
			res.Added++
		}
	}
	if h.Progress != nil {
		h.Progress(len(todo), len(todo))
	}

	if h.Mode == Full {
		present := make(map[string]bool, len(paths))
		for _, rel := range paths {
			present[rel] = true
		}
		var gone []string
		for rel := range sources {
			if !present[rel] {
				gone = append(gone, rel)
			}
		}
		if err := db.DeleteCatalogPaths(user, gone); err != nil {
			return res, fmt.Errorf("forget removed files: %w", err)
		}
	}
	return res, nil
}

// Scan lists the files of the archive (relative paths), the ones a run
// would index.
func Scan(ctx context.Context, archive storage.FS) ([]string, error) {
	var paths []string
	err := storage.Walk(ctx, archive, "", func(rel string, e storage.Entry) error {
		paths = append(paths, rel)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk archive: %w", err)
	}
	return paths, nil
}

// extractText reads a file's text, downloading it first if the archive is
// not a folder on this machine.
func extractText(ctx context.Context, archive storage.FS, rel string, ocrClient *ocr.Client, maxPages int, dpi float64) (string, error) {
	local, cleanup, err := storage.Fetch(ctx, archive, rel)
	if err != nil {
		return "", err
	}
	defer cleanup()
	text, _, err := extract.ExtractText(ctx, ocrClient, local, maxPages, dpi)
	return text, err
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
