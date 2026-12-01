// Package index builds and maintains the catalog of the user's existing
// document archive, used as grounding context for suggestions.
package index

import (
	"context"
	"fmt"
	"log"
	stdpath "path"
	"sort"
	"strings"
	"time"

	"docifier/internal/extract"
	"docifier/internal/ocr"
	"docifier/internal/ollama"
	"docifier/internal/storage"
	"docifier/internal/store"
	"docifier/internal/timing"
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
	// Started is told each file as its indexing begins, with the recorder
	// that times its steps; rec.Live tells which step is running, and may be
	// read from another goroutine while the file is indexed.
	Started func(rel string, rec *timing.Recorder)
	// Finished is told each file once it is indexed (not when the run ends
	// on an error half way through it).
	Finished func(rel string, rec *timing.Recorder)
	// Wait is called before each file; it may block (e.g. while paused), and
	// ends the run by returning an error.
	Wait func(ctx context.Context) error
}

// Result is what a run did.
type Result struct {
	Added   int // files that were not in the catalog before
	Indexed int // files read and embedded (new ones and re-done ones)
}

// Sync walks the user's archive and indexes every PDF in it (other files,
// such as videos or spreadsheets, are skipped: see storage.IsPDF): files not yet in the
// catalog, and files already there with only a "path" embedding (see
// below), are (re-)embedded. Content embeddings — from OCR'd text, via
// extract.ExtractText — are tried first, since they let the retrieval that
// grounds filing suggestions compare documents by what they actually say
// rather than by how they happened to get named. A file that can't be
// OCR'd (OCR failure, no extractable text) falls back to a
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
	files, err := scanFiles(ctx, archive)
	if err != nil {
		return res, err
	}
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.rel
	}
	if h.Walked != nil {
		h.Walked(paths)
	}

	sources, err := db.CatalogSources(user)
	if err != nil {
		return res, fmt.Errorf("check catalog: %w", err)
	}
	var todo []scannedFile
	covered := make(map[string]int) // per folder: files whose content embedding stays as is
	for _, f := range files {
		if h.Mode == Full || sources[f.rel] != "content" {
			todo = append(todo, f)
		} else {
			covered[stdpath.Dir(f.rel)]++
		}
	}
	todo = breadthFirst(todo, covered)

	for i, f := range todo {
		rel := f.rel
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
		rec := timing.New()
		if h.Started != nil {
			h.Started(rel, rec)
		}

		text, extractErr := extractText(ctx, archive, rel, ocrClient, maxPages, dpi, rec)
		if extractErr != nil || strings.TrimSpace(text) == "" {
			if extractErr != nil {
				if err := ctx.Err(); err != nil {
					return res, err
				}
				log.Printf("index: extract text for %s: %v (falling back to path embedding)", rel, extractErr)
				rec.SetNote(fmt.Sprintf("Couldn't read its text (%v), so it is indexed by its folder and name only.", extractErr))
			} else {
				rec.SetNote("It has no readable text, so it is indexed by its folder and name only.")
			}
			start := rec.Begin(timing.Embed)
			embedding, err := client.Embed(ctx, embedModel, structuralText(dir, filename))
			rec.Since(timing.Embed, start)
			if err != nil {
				return res, fmt.Errorf("embed %s: %w", rel, err)
			}
			entry.Embedding = vec.Encode(embedding)
			entry.EmbeddingSource = "path"
		} else {
			start := rec.Begin(timing.Embed)
			embedding, err := client.Embed(ctx, embedModel, text)
			rec.Since(timing.Embed, start)
			if err != nil {
				return res, fmt.Errorf("embed %s: %w", rel, err)
			}
			entry.ContentText = text
			entry.Embedding = vec.Encode(embedding)
			entry.EmbeddingSource = "content"
		}

		start := rec.Begin(timing.Save)
		if err := db.InsertCatalogEntry(user, entry); err != nil {
			return res, fmt.Errorf("insert catalog entry %s: %w", rel, err)
		}
		rec.Since(timing.Save, start)
		rec.End()
		if err := db.RecordProcessing(user, store.StatsIndex, rel, rec); err != nil {
			log.Printf("index: record statistics for %s: %v", rel, err)
		}
		if h.Finished != nil {
			h.Finished(rel, rec)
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

// Scan lists the PDFs of the archive (relative paths, in walk order), the
// files a run would index.
func Scan(ctx context.Context, archive storage.FS) ([]string, error) {
	files, err := scanFiles(ctx, archive)
	if err != nil {
		return nil, err
	}
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.rel
	}
	return paths, nil
}

// scannedFile is a PDF found by the walk.
type scannedFile struct {
	rel     string
	modTime time.Time
}

func scanFiles(ctx context.Context, archive storage.FS) ([]scannedFile, error) {
	var files []scannedFile
	err := storage.Walk(ctx, archive, "", func(rel string, e storage.Entry) error {
		if !storage.IsPDF(rel) {
			return nil
		}
		files = append(files, scannedFile{rel: rel, modTime: e.ModTime})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk archive: %w", err)
	}
	return files, nil
}

// breadthFirst orders the files to index so that every folder gets its first
// document indexed before any folder gets its second, and so on. Retrieval
// can only propose a folder (and learn its naming style) once at least one of
// its documents is in the catalog, so a run that went folder by folder would
// leave most of the archive invisible to suggestions until it was nearly
// done; this way the whole taxonomy shows up early and fills in depth later.
//
// covered counts, per folder, the documents already indexed that this run
// keeps: a folder that already has some is behind those that have none, so a
// resumed run carries on the same pattern instead of starting over. Within a
// folder the newest file goes first, as the best sample of how that folder is
// named today; folders keep walk order among themselves.
func breadthFirst(files []scannedFile, covered map[string]int) []scannedFile {
	byDir := make(map[string][]scannedFile)
	var dirs []string
	for _, f := range files {
		dir := stdpath.Dir(f.rel)
		if _, ok := byDir[dir]; !ok {
			dirs = append(dirs, dir)
		}
		byDir[dir] = append(byDir[dir], f)
	}

	type ranked struct {
		f        scannedFile
		round    int
		dirOrder int
	}
	out := make([]ranked, 0, len(files))
	for i, dir := range dirs {
		group := byDir[dir]
		sort.SliceStable(group, func(a, b int) bool { return group[a].modTime.After(group[b].modTime) })
		for j, f := range group {
			out = append(out, ranked{f: f, round: covered[dir] + j, dirOrder: i})
		}
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].round != out[b].round {
			return out[a].round < out[b].round
		}
		return out[a].dirOrder < out[b].dirOrder
	})

	ordered := make([]scannedFile, len(out))
	for i, r := range out {
		ordered[i] = r.f
	}
	return ordered
}

// extractText reads a file's text, downloading it first if the archive is
// not a folder on this machine; rec is told how long each step took.
func extractText(ctx context.Context, archive storage.FS, rel string, ocrClient *ocr.Client, maxPages int, dpi float64, rec *timing.Recorder) (string, error) {
	start := rec.Begin(timing.Fetch)
	local, cleanup, err := storage.Fetch(ctx, archive, rel)
	rec.Since(timing.Fetch, start)
	if err != nil {
		return "", err
	}
	defer cleanup()
	text, _, err := extract.ExtractText(ctx, ocrClient, local, maxPages, dpi, rec)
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
