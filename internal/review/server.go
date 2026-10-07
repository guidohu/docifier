// Package review serves the JSON API behind the Vue review UI (see /web),
// where the user accepts, edits or rejects each suggested filing before any
// file actually moves, configures the app (folders, models), and browses
// the server's filesystem to pick folders — plus the built UI itself.
package review

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	stdpath "path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"docifier/internal/app"
	"docifier/internal/store"
	"docifier/internal/suggest"
	"docifier/internal/vec"
	"docifier/internal/webui"
)

type Server struct {
	App *app.App
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/pending", s.handleAPIPending)
	mux.HandleFunc("POST /api/pending/{id}/accept", s.handleAPIAccept)
	mux.HandleFunc("POST /api/pending/{id}/reject", s.handleAPIReject)
	mux.HandleFunc("POST /api/pending/{id}/retry", s.handleAPIRetry)
	mux.HandleFunc("GET /api/pending/{id}/file", s.handleAPIPendingFile)
	mux.HandleFunc("GET /api/archive/status", s.handleAPIArchiveStatus)
	mux.HandleFunc("POST /api/archive/sync", s.handleAPIArchiveSync)
	mux.HandleFunc("GET /api/archive/browse", s.handleAPIArchiveBrowse)
	mux.HandleFunc("GET /api/archive/file", s.handleAPIArchiveFile)
	mux.HandleFunc("GET /api/settings", s.handleAPIGetSettings)
	mux.HandleFunc("PUT /api/settings", s.handleAPIPutSettings)
	mux.HandleFunc("GET /api/ollama/tags", s.handleAPIOllamaTags)
	mux.HandleFunc("GET /api/browse", s.handleAPIBrowse)
	mux.HandleFunc("GET /thumbnail/{id}", s.handleThumbnail)
	mux.Handle("/", spaHandler(webui.FS()))
	return mux
}

// --- DTOs: control exactly what the frontend sees, independent of the
// store package's internal field names/casing. ---

type pendingDTO struct {
	ID                int64                  `json:"id"`
	SourcePath        string                 `json:"sourcePath"`
	DocType           string                 `json:"docType,omitempty"`
	DocDate           string                 `json:"docDate,omitempty"`
	Summary           string                 `json:"summary,omitempty"`
	SuggestedDir      string                 `json:"suggestedDir,omitempty"`
	SuggestedFilename string                 `json:"suggestedFilename,omitempty"`
	Candidates        []suggest.DirCandidate `json:"candidates,omitempty"`
	Neighbors         []suggest.NeighborInfo `json:"neighbors,omitempty"`
	Rationale         string                 `json:"rationale,omitempty"`
	Confidence        float64                `json:"confidence,omitempty"`
	Error             string                 `json:"error,omitempty"`
	ErrorStage        string                 `json:"errorStage,omitempty"`
	Stage             string                 `json:"stage,omitempty"`
	StageDetail       string                 `json:"stageDetail,omitempty"`
	StageProgress     float64                `json:"stageProgress,omitempty"`
	StageOutput       string                 `json:"stageOutput,omitempty"`
	CreatedAt         string                 `json:"createdAt,omitempty"`
}

func toPendingDTO(p store.PendingItem) pendingDTO {
	dto := pendingDTO{
		ID: p.ID, SourcePath: p.SourcePath, DocType: p.DocType, DocDate: p.DocDate,
		Summary: p.Summary, SuggestedDir: p.SuggestedDir, SuggestedFilename: p.SuggestedFilename,
		Rationale: p.Rationale, Confidence: p.Confidence, Error: p.Error, ErrorStage: p.ErrorStage,
		Stage: p.Stage, StageDetail: p.StageDetail, StageProgress: p.StageProgress, StageOutput: p.StageOutput,
	}
	if p.CandidatesJSON != "" {
		if err := json.Unmarshal([]byte(p.CandidatesJSON), &dto.Candidates); err != nil {
			log.Printf("decode candidates for pending %d: %v", p.ID, err)
		}
	}
	if p.NeighborsJSON != "" {
		if err := json.Unmarshal([]byte(p.NeighborsJSON), &dto.Neighbors); err != nil {
			log.Printf("decode neighbors for pending %d: %v", p.ID, err)
		}
	}
	if !p.CreatedAt.IsZero() {
		dto.CreatedAt = p.CreatedAt.Format("2006-01-02 15:04:05")
	}
	return dto
}

func toPendingDTOs(items []store.PendingItem) []pendingDTO {
	out := make([]pendingDTO, len(items))
	for i, p := range items {
		out[i] = toPendingDTO(p)
	}
	return out
}

type pendingListResponse struct {
	Processing []pendingDTO `json:"processing"`
	Pending    []pendingDTO `json:"pending"`
	Errored    []pendingDTO `json:"errored"`
	Rejected   []pendingDTO `json:"rejected"`
}

func (s *Server) handleAPIPending(w http.ResponseWriter, r *http.Request) {
	db := s.App.DB
	processing, err := db.PendingByStatus("processing")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	pending, err := db.PendingByStatus("pending")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	errored, err := db.PendingByStatus("error")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	rejected, err := db.PendingByStatus("rejected")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, pendingListResponse{
		Processing: toPendingDTOs(processing),
		Pending:    toPendingDTOs(pending),
		Errored:    toPendingDTOs(errored),
		Rejected:   toPendingDTOs(rejected),
	})
}

func (s *Server) handleThumbnail(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	png, err := s.App.DB.PendingThumbnail(id)
	if err != nil || len(png) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Write(png)
}

// handleAPIPendingFile serves a pending item's source document inline so
// the review UI can show the real PDF next to the suggestion form. The path
// comes from the DB row (never from the request), and Range requests work via
// http.ServeContent so PDF viewers can seek.
func (s *Server) handleAPIPendingFile(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	item, err := s.App.DB.PendingByID(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	f, err := os.Open(item.SourcePath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}

	filename := filepath.Base(item.SourcePath)
	w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename=%q", filename))
	http.ServeContent(w, r, filename, info.ModTime(), f)
}

type acceptRequest struct {
	Dir      string `json:"dir"`
	Filename string `json:"filename"`
}

func (s *Server) handleAPIAccept(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	var body acceptRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	db := s.App.DB
	item, err := db.PendingByID(id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "not found")
		return
	}

	settings := s.App.Settings()
	dir := filepath.Clean(strings.TrimSpace(body.Dir))
	filename := strings.TrimSpace(body.Filename)
	if filename == "" {
		writeJSONError(w, http.StatusBadRequest, "filename cannot be empty")
		return
	}

	dest, err := safeJoin(settings.ArchiveDir, dir, filename)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if _, err := os.Stat(dest); err == nil {
		writeJSONError(w, http.StatusConflict, fmt.Sprintf("a file already exists at %s", dest))
		return
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "create destination folder: "+err.Error())
		return
	}
	if err := moveFile(item.SourcePath, dest); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "move file: "+err.Error())
		return
	}

	ctx := context.Background()
	embedText := item.ExtractedText
	if strings.TrimSpace(embedText) == "" {
		embedText = item.Summary
	}
	embedding, err := s.App.Client().Embed(ctx, settings.EmbedModel, embedText)
	if err != nil {
		log.Printf("embed accepted doc %s: %v (catalog entry will lack content embedding)", dest, err)
	}

	relDir, err := filepath.Rel(settings.ArchiveDir, filepath.Dir(dest))
	if err != nil {
		relDir = dir
	}
	encoded := vec.Encode(embedding)
	if err := db.InsertCatalogEntry(store.CatalogEntry{
		Path:            dest,
		Dir:             relDir,
		Filename:        filepath.Base(dest),
		DocType:         item.DocType,
		ContentText:     item.ExtractedText,
		Embedding:       encoded,
		EmbeddingSource: "content",
	}); err != nil {
		log.Printf("insert catalog entry for %s: %v", dest, err)
	}

	if err := db.InsertCorrection(item.ExtractedText, item.DocType, item.SuggestedDir, item.SuggestedFilename, relDir, filepath.Base(dest), encoded); err != nil {
		log.Printf("insert correction for %s: %v", dest, err)
	}

	if err := db.ResolvePending(id, "accepted"); err != nil {
		log.Printf("resolve pending %d: %v", id, err)
	}

	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAPIReject(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.App.DB.ResolvePending(id, "rejected"); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleAPIRetry re-runs the full pipeline for a previously-failed (or any
// other) pending item's source file, without needing to touch the file or
// restart the app. Runs in the background — processing can take a while —
// so the item's status changes once the next poll of GET /api/pending
// picks up the result, same as a first-time scan appearing.
func (s *Server) handleAPIRetry(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	item, err := s.App.DB.PendingByID(id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "not found")
		return
	}

	if _, err := os.Stat(item.SourcePath); err != nil {
		writeJSONError(w, http.StatusConflict, "source file no longer exists at "+item.SourcePath)
		return
	}

	// Two concurrent runs over the same file would race on its pending row.
	if item.Status == "processing" {
		writeJSONError(w, http.StatusConflict, "already being processed")
		return
	}

	// Flip to "processing" before returning so the very next poll of
	// GET /api/pending already lists it under Processing, rather than
	// still showing the stale suggestion until the goroutine gets going.
	if _, err := s.App.DB.MarkProcessing(item.SourcePath); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	go s.App.Reprocess(context.Background(), item.SourcePath)

	w.WriteHeader(http.StatusAccepted)
}

type archiveStatusDTO struct {
	ArchiveDir   string `json:"archiveDir"`
	CatalogCount int    `json:"catalogCount"`
	Running      bool   `json:"running"`
	Done         int    `json:"done"`
	Total        int    `json:"total"`
	LastAdded    int    `json:"lastAdded"`
	LastErr      string `json:"lastErr,omitempty"`
	HasRunOnce   bool   `json:"hasRunOnce"`
	StartedAt    string `json:"startedAt,omitempty"`
	FinishedAt   string `json:"finishedAt,omitempty"`
}

func (s *Server) archiveStatus() (archiveStatusDTO, error) {
	count, err := s.App.DB.CatalogCount()
	if err != nil {
		return archiveStatusDTO{}, err
	}
	st := s.App.Tracker.Snapshot()
	dto := archiveStatusDTO{
		ArchiveDir: s.App.Settings().ArchiveDir, CatalogCount: count,
		Running: st.Running, Done: st.Done, Total: st.Total,
		LastAdded: st.LastAdded, LastErr: st.LastErr, HasRunOnce: st.HasRunOnce,
	}
	if !st.StartedAt.IsZero() {
		dto.StartedAt = st.StartedAt.Format("2006-01-02 15:04:05")
	}
	if !st.FinishedAt.IsZero() {
		dto.FinishedAt = st.FinishedAt.Format("2006-01-02 15:04:05")
	}
	return dto, nil
}

func (s *Server) handleAPIArchiveStatus(w http.ResponseWriter, r *http.Request) {
	dto, err := s.archiveStatus()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// handleAPIArchiveSync is how "training the app on a folder" is exposed in
// the UI: it (re-)scans the configured archive directory for files not yet
// in the catalog and indexes them, in the background. It only ever adds
// documents already filed under the archive folder; it doesn't read or move
// anything in the upload folder.
func (s *Server) handleAPIArchiveSync(w http.ResponseWriter, r *http.Request) {
	s.App.SyncArchive()
	dto, err := s.archiveStatus()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

type archiveEntryDTO struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsDir     bool   `json:"isDir"`
	Size      int64  `json:"size,omitempty"`
	ModTime   string `json:"modTime,omitempty"`
	FileCount int    `json:"fileCount,omitempty"`
	DirSize   int64  `json:"dirSize,omitempty"`
}

type archiveBrowseResponse struct {
	Path    string            `json:"path"`
	Parent  string            `json:"parent,omitempty"`
	Entries []archiveEntryDTO `json:"entries"`
}

// cleanRelPath normalizes a "/"-separated relative path coming from a query
// string: strips any leading slashes and resolves "." / ".." segments, so
// the result is always relative (never escapes via a leading "/" or "..").
func cleanRelPath(p string) string {
	p = stdpath.Clean("/" + p)
	p = strings.TrimPrefix(p, "/")
	if p == "." {
		p = ""
	}
	return p
}

// dirStats walks root and returns the total number of regular files and
// their combined size. Entries that can't be stat'd (permissions, races)
// are skipped rather than failing the whole walk.
func dirStats(root string) (count int, size int64, err error) {
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		count++
		size += info.Size()
		return nil
	})
	return count, size, err
}

// handleAPIArchiveBrowse lists the contents of a directory under the
// configured archive root, powering the archive tab's file browser. Each
// subdirectory entry is annotated with its recursive file count and total
// size so the UI can show "N files, X MB" without a separate round trip.
func (s *Server) handleAPIArchiveBrowse(w http.ResponseWriter, r *http.Request) {
	settings := s.App.Settings()
	if settings.ArchiveDir == "" {
		writeJSONError(w, http.StatusBadRequest, "archive directory is not configured")
		return
	}

	relPath := cleanRelPath(r.URL.Query().Get("path"))

	abs, err := safeJoin(settings.ArchiveDir, relPath, "")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		writeJSONError(w, http.StatusBadRequest, "not a directory: "+relPath)
		return
	}

	entries, err := os.ReadDir(abs)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	resp := archiveBrowseResponse{Path: relPath, Entries: []archiveEntryDTO{}}
	if relPath != "" {
		resp.Parent = stdpath.Dir(relPath)
		if resp.Parent == "." {
			resp.Parent = ""
		}
	}

	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		childRel := stdpath.Join(relPath, e.Name())
		childAbs := filepath.Join(abs, e.Name())
		dto := archiveEntryDTO{Name: e.Name(), Path: childRel, IsDir: e.IsDir()}
		if e.IsDir() {
			count, size, err := dirStats(childAbs)
			if err != nil {
				log.Printf("stat archive dir %s: %v", childAbs, err)
			}
			dto.FileCount = count
			dto.DirSize = size
		} else if info, err := e.Info(); err == nil {
			dto.Size = info.Size()
			dto.ModTime = info.ModTime().Format("2006-01-02 15:04:05")
		}
		resp.Entries = append(resp.Entries, dto)
	}

	sort.Slice(resp.Entries, func(i, j int) bool {
		if resp.Entries[i].IsDir != resp.Entries[j].IsDir {
			return resp.Entries[i].IsDir
		}
		return strings.ToLower(resp.Entries[i].Name) < strings.ToLower(resp.Entries[j].Name)
	})

	writeJSON(w, http.StatusOK, resp)
}

// handleAPIArchiveFile serves a single file from under the archive root,
// either as an inline response (so the browser can render PDFs in a tab or
// iframe) or, with ?download=1, as an attachment. Range requests are
// supported via http.ServeContent so PDF viewers can jump around the file.
func (s *Server) handleAPIArchiveFile(w http.ResponseWriter, r *http.Request) {
	settings := s.App.Settings()
	if settings.ArchiveDir == "" {
		writeJSONError(w, http.StatusBadRequest, "archive directory is not configured")
		return
	}

	relPath := cleanRelPath(r.URL.Query().Get("path"))
	if relPath == "" {
		writeJSONError(w, http.StatusBadRequest, "missing path")
		return
	}

	abs, err := safeJoin(settings.ArchiveDir, relPath, "")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	info, err := os.Stat(abs)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}

	f, err := os.Open(abs)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer f.Close()

	filename := filepath.Base(abs)
	disposition := "inline"
	if r.URL.Query().Get("download") == "1" {
		disposition = "attachment"
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"`, disposition, filename))
	http.ServeContent(w, r, filename, info.ModTime(), f)
}

type settingsDTO struct {
	UploadDir   string `json:"uploadDir"`
	ArchiveDir  string `json:"archiveDir"`
	OllamaHost  string `json:"ollamaHost"`
	OCRHost     string `json:"ocrHost"`
	VisionModel string `json:"visionModel"`
	EmbedModel  string `json:"embedModel"`
	Configured  bool   `json:"configured"`
}

func toSettingsDTO(s store.Settings) settingsDTO {
	return settingsDTO{
		UploadDir: s.UploadDir, ArchiveDir: s.ArchiveDir, OllamaHost: s.OllamaHost, OCRHost: s.OCRHost,
		VisionModel: s.VisionModel, EmbedModel: s.EmbedModel, Configured: s.Configured(),
	}
}

func (s *Server) handleAPIGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, toSettingsDTO(s.App.Settings()))
}

// handleAPIPutSettings is how folders and models become editable in the
// UI (the setup wizard and the Settings page both post here): it validates,
// persists, and — via App.Update — applies the change live (restarts the
// watcher on a new upload folder, re-indexes on a new archive folder,
// rebuilds the Ollama/OCR clients on a new host), no restart required.
func (s *Server) handleAPIPutSettings(w http.ResponseWriter, r *http.Request) {
	var body settingsDTO
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	next := store.Settings{
		UploadDir:   strings.TrimSpace(body.UploadDir),
		ArchiveDir:  strings.TrimSpace(body.ArchiveDir),
		OllamaHost:  strings.TrimSpace(body.OllamaHost),
		OCRHost:     strings.TrimSpace(body.OCRHost),
		VisionModel: strings.TrimSpace(body.VisionModel),
		EmbedModel:  strings.TrimSpace(body.EmbedModel),
	}

	if err := s.App.Update(next); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, toSettingsDTO(s.App.Settings()))
}

// handleAPIOllamaTags lists models already pulled on the configured Ollama
// server, so the Settings page can offer a picker instead of a blind text
// field. Failure (e.g. Ollama not running) isn't fatal to the page — the
// frontend just falls back to free text entry.
func (s *Server) handleAPIOllamaTags(w http.ResponseWriter, r *http.Request) {
	tags, err := s.App.Client().Tags(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string][]string{"models": tags})
}

type browseEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type browseResponse struct {
	Path    string        `json:"path"`
	Parent  string        `json:"parent,omitempty"`
	Entries []browseEntry `json:"entries"`
}

// handleAPIBrowse lists subdirectories of path (defaulting to the user's
// home directory), powering the folder picker in the setup wizard/Settings
// page. Unlike safeJoin elsewhere, this intentionally isn't confined to any
// root — picking the upload/archive folder means navigating the whole
// filesystem the server can see.
func (s *Server) handleAPIBrowse(w http.ResponseWriter, r *http.Request) {
	reqPath := r.URL.Query().Get("path")
	if reqPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = string(filepath.Separator)
		}
		reqPath = home
	}
	reqPath = filepath.Clean(reqPath)

	info, err := os.Stat(reqPath)
	if err != nil || !info.IsDir() {
		writeJSONError(w, http.StatusBadRequest, "not a directory: "+reqPath)
		return
	}

	entries, err := os.ReadDir(reqPath)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Entries defaults to a non-nil empty slice so a folder with no
	// subfolders serializes as "entries":[] rather than "entries":null —
	// the frontend indexes into it unconditionally.
	resp := browseResponse{Path: reqPath, Entries: []browseEntry{}}
	if parent := filepath.Dir(reqPath); parent != reqPath {
		resp.Parent = parent
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		resp.Entries = append(resp.Entries, browseEntry{Name: e.Name(), Path: filepath.Join(reqPath, e.Name())})
	}
	sort.Slice(resp.Entries, func(i, j int) bool {
		return strings.ToLower(resp.Entries[i].Name) < strings.ToLower(resp.Entries[j].Name)
	})

	writeJSON(w, http.StatusOK, resp)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write json response: %v", err)
	}
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	log.Printf("api error (%d): %s", status, msg)
	writeJSON(w, status, map[string]string{"error": msg})
}

func parseID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid id %q", s)
	}
	return id, nil
}

// safeJoin resolves dir/filename under root and refuses anything that
// escapes it (e.g. via "..").
func safeJoin(root, dir, filename string) (string, error) {
	joined := filepath.Join(root, dir, filename)
	cleanRoot := filepath.Clean(root)
	if joined != cleanRoot && !strings.HasPrefix(joined, cleanRoot+string(filepath.Separator)) {
		return "", fmt.Errorf("destination escapes archive root")
	}
	return joined, nil
}

// moveFile renames src to dst, falling back to copy+remove if they're on
// different filesystems (os.Rename can't cross devices).
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}

	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Remove(src)
}

// spaHandler serves the embedded Vue build, falling back to index.html for
// any path that isn't an actual file so client-side routing (vue-router's
// history mode) keeps working on a full page load or refresh.
func spaHandler(fsys fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(fsys))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(stdpath.Clean(r.URL.Path), "/")
		if p == "" || p == "." {
			p = "index.html"
		}
		if _, err := fs.Stat(fsys, p); err != nil {
			data, rerr := fs.ReadFile(fsys, "index.html")
			if rerr != nil {
				http.Error(w, "ui assets missing from build", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(data)
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}
