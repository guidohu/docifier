// Package review serves the JSON API behind the Vue review UI (see /web),
// where each logged-in user accepts, edits or rejects the suggested filings
// of their own scans before any file actually moves, and configures their
// folders — plus the built UI itself. Every handler works on the data of the
// user the session belongs to, and nothing else.
package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	stdpath "path"
	"sort"
	"strconv"
	"strings"

	"docifier/internal/app"
	"docifier/internal/auth"
	"docifier/internal/index"
	"docifier/internal/storage"
	"docifier/internal/store"
	"docifier/internal/suggest"
	"docifier/internal/vec"
	"docifier/internal/webui"
)

type Server struct {
	App  *app.App
	Auth *auth.Auth
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.Auth.Register(mux)
	mux.HandleFunc("GET /api/pending", s.handleAPIPending)
	mux.HandleFunc("POST /api/pending/{id}/accept", s.handleAPIAccept)
	mux.HandleFunc("POST /api/pending/{id}/reject", s.handleAPIReject)
	mux.HandleFunc("POST /api/pending/{id}/retry", s.handleAPIRetry)
	mux.HandleFunc("POST /api/pending/reprocess-all", s.handleAPIReprocessAll)
	mux.HandleFunc("POST /api/pending/{id}/undo", s.handleAPIUndo)
	mux.HandleFunc("GET /api/accepted", s.handleAPIAccepted)
	mux.HandleFunc("GET /api/pending/{id}/file", s.handleAPIPendingFile)
	mux.HandleFunc("GET /api/archive/status", s.handleAPIArchiveStatus)
	mux.HandleFunc("POST /api/archive/sync", s.handleAPIArchiveSync)
	mux.HandleFunc("POST /api/archive/scan", s.handleAPIArchiveScan)
	mux.HandleFunc("POST /api/archive/index", s.handleAPIArchiveIndex)
	mux.HandleFunc("POST /api/archive/pause", s.handleAPIArchiveControl)
	mux.HandleFunc("POST /api/archive/resume", s.handleAPIArchiveControl)
	mux.HandleFunc("POST /api/archive/stop", s.handleAPIArchiveControl)
	mux.HandleFunc("GET /api/archive/browse", s.handleAPIArchiveBrowse)
	mux.HandleFunc("GET /api/archive/file", s.handleAPIArchiveFile)
	mux.HandleFunc("GET /api/settings", s.handleAPIGetSettings)
	mux.HandleFunc("PUT /api/settings", s.handleAPIPutSettings)
	mux.HandleFunc("GET /api/ollama/tags", s.handleAPIOllamaTags)
	mux.HandleFunc("POST /api/browse", s.handleAPIBrowse)
	mux.HandleFunc("GET /thumbnail/{id}", s.handleThumbnail)
	mux.Handle("/", spaHandler(webui.FS()))
	return s.Auth.Middleware(mux)
}

// userOf returns the logged-in user of the request and their runtime state.
func (s *Server) userOf(r *http.Request) (string, *app.UserState) {
	name := auth.UserFrom(r.Context())
	return name, s.App.User(name)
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
	DateOptions       []suggest.DateOption   `json:"dateOptions,omitempty"`
	Neighbors         []suggest.NeighborInfo `json:"neighbors,omitempty"`
	Prompts           []suggest.Prompt       `json:"prompts,omitempty"`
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
	if p.PromptsJSON != "" {
		if err := json.Unmarshal([]byte(p.PromptsJSON), &dto.Prompts); err != nil {
			log.Printf("decode prompts for pending %d: %v", p.ID, err)
		}
	}
	if p.DateOptionsJSON != "" {
		if err := json.Unmarshal([]byte(p.DateOptionsJSON), &dto.DateOptions); err != nil {
			log.Printf("decode date options for pending %d: %v", p.ID, err)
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
	user, _ := s.userOf(r)
	db := s.App.DB
	lists := map[string][]store.PendingItem{}
	for _, status := range []string{"processing", "pending", "error", "rejected"} {
		items, err := db.PendingByStatus(user, status)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		lists[status] = items
	}
	writeJSON(w, http.StatusOK, pendingListResponse{
		Processing: toPendingDTOs(lists["processing"]),
		Pending:    toPendingDTOs(lists["pending"]),
		Errored:    toPendingDTOs(lists["error"]),
		Rejected:   toPendingDTOs(lists["rejected"]),
	})
}

func (s *Server) handleThumbnail(w http.ResponseWriter, r *http.Request) {
	user, _ := s.userOf(r)
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	png, err := s.App.DB.PendingThumbnail(user, id)
	if err != nil || len(png) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Write(png)
}

// handleAPIPendingFile serves a pending item's source document inline so
// the review UI can show the real PDF next to the suggestion form. The path
// comes from the user's own DB row (never from the request), and Range
// requests work so PDF viewers can seek.
func (s *Server) handleAPIPendingFile(w http.ResponseWriter, r *http.Request) {
	user, u := s.userOf(r)
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	item, err := s.App.DB.PendingByID(user, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	upload := u.Upload()
	if upload == nil {
		http.NotFound(w, r)
		return
	}
	if e, err := upload.Stat(r.Context(), item.SourcePath); err != nil || e.IsDir {
		http.NotFound(w, r)
		return
	}
	storage.ServeFile(w, r, upload, item.SourcePath, false)
}

type acceptRequest struct {
	Dir      string `json:"dir"`
	Filename string `json:"filename"`
}

func (s *Server) handleAPIAccept(w http.ResponseWriter, r *http.Request) {
	user, u := s.userOf(r)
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
	item, err := db.PendingByID(user, id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "not found")
		return
	}

	upload, archive := u.Upload(), u.Archive()
	if upload == nil || archive == nil {
		writeJSONError(w, http.StatusConflict, "the upload or archive folder is not available — check it in Settings")
		return
	}

	filename := strings.TrimSpace(body.Filename)
	if filename == "" {
		writeJSONError(w, http.StatusBadRequest, "filename cannot be empty")
		return
	}
	if strings.ContainsAny(filename, "/\\") {
		writeJSONError(w, http.StatusBadRequest, "the filename must not contain slashes — put folders in the folder field")
		return
	}
	dirRel, err := storage.Clean(strings.TrimSpace(body.Dir))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "destination escapes archive root")
		return
	}
	destRel := storage.Join(dirRel, filename)

	ctx := r.Context()
	exists, err := storage.Exists(ctx, archive, destRel)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "check destination: "+err.Error())
		return
	}
	if exists {
		writeJSONError(w, http.StatusConflict, fmt.Sprintf("a file already exists at %s", destRel))
		return
	}

	// With several archive folders the destination must be inside one of them.
	var noMount *storage.NoMountError
	if err := archive.MkdirAll(ctx, dirRel); err != nil {
		if errors.As(err, &noMount) {
			writeJSONError(w, http.StatusBadRequest, noMount.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "create destination folder: "+err.Error())
		return
	}
	if err := storage.Transfer(ctx, upload, item.SourcePath, archive, destRel); err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.As(err, &noMount):
			writeJSONError(w, http.StatusBadRequest, noMount.Error())
			return
		case errors.Is(err, storage.ErrExist):
			status = http.StatusConflict
		}
		writeJSONError(w, status, "move file: "+err.Error())
		return
	}

	embedText := item.ExtractedText
	if strings.TrimSpace(embedText) == "" {
		embedText = item.Summary
	}
	models := s.App.Models()
	embedding, err := s.App.Client().Embed(context.Background(), models.EmbedModel, embedText)
	if err != nil {
		log.Printf("embed accepted doc %s: %v (catalog entry will lack content embedding)", destRel, err)
	}

	catalogDir := dirRel
	if catalogDir == "" {
		catalogDir = "."
	}
	encoded := vec.Encode(embedding)
	if err := db.InsertCatalogEntry(user, store.CatalogEntry{
		Path:            destRel,
		Dir:             catalogDir,
		Filename:        filename,
		DocType:         item.DocType,
		ContentText:     item.ExtractedText,
		Embedding:       encoded,
		EmbeddingSource: "content",
	}); err != nil {
		log.Printf("insert catalog entry for %s: %v", destRel, err)
	}

	correctionID, err := db.InsertCorrection(user, item.ExtractedText, item.DocType, item.SuggestedDir, item.SuggestedFilename, catalogDir, filename, encoded)
	if err != nil {
		log.Printf("insert correction for %s: %v", destRel, err)
	}

	// Remember where the file went (and which correction this created) so
	// the move can be undone.
	if err := db.MarkAccepted(user, id, destRel, correctionID); err != nil {
		log.Printf("resolve pending %d: %v", id, err)
	}

	w.WriteHeader(http.StatusNoContent)
}

// handleAPIUndo moves an accepted document back into the upload folder under
// the name it arrived with, and puts it back in the review queue with its
// suggestion. Nothing is overwritten: if the file is no longer where it was
// put, or its old name is taken in the upload folder, it says so and changes
// nothing.
func (s *Server) handleAPIUndo(w http.ResponseWriter, r *http.Request) {
	user, u := s.userOf(r)
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	db := s.App.DB
	item, err := db.PendingByID(user, id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "not found")
		return
	}
	if item.Status != "accepted" || item.AcceptedPath == "" {
		writeJSONError(w, http.StatusConflict, "this document was not moved by docifier, or has already been moved back")
		return
	}

	upload, archive := u.Upload(), u.Archive()
	if upload == nil || archive == nil {
		writeJSONError(w, http.StatusConflict, "the upload or archive folder is not available — check it in Settings")
		return
	}

	ctx := r.Context()
	if ok, err := storage.Exists(ctx, archive, item.AcceptedPath); err != nil {
		writeJSONError(w, http.StatusBadGateway, "check the archive: "+err.Error())
		return
	} else if !ok {
		writeJSONError(w, http.StatusConflict, fmt.Sprintf("the file is no longer at %s in your archive — was it moved or renamed?", item.AcceptedPath))
		return
	}
	if ok, err := storage.Exists(ctx, upload, item.SourcePath); err != nil {
		writeJSONError(w, http.StatusBadGateway, "check the upload folder: "+err.Error())
		return
	} else if ok {
		writeJSONError(w, http.StatusConflict, fmt.Sprintf("a file named %s is already in your upload folder", item.SourcePath))
		return
	}

	if dir := stdpath.Dir(item.SourcePath); dir != "." {
		if err := upload.MkdirAll(ctx, dir); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "create folder in the upload folder: "+err.Error())
			return
		}
	}
	if err := storage.Transfer(ctx, archive, item.AcceptedPath, upload, item.SourcePath); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, storage.ErrExist) {
			status = http.StatusConflict
		}
		writeJSONError(w, status, "move file back: "+err.Error())
		return
	}

	// The file is back; now forget the decision it stood for.
	if _, err := db.UndoAccepted(user, id, item.AcceptedPath, item.CorrectionID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "the file was moved back, but updating the queue failed: "+err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type acceptedDTO struct {
	ID int64 `json:"id"`
	// OriginalName is what the file was called in the upload folder (and is
	// called again after Undo); Destination is where it is now.
	OriginalName string `json:"originalName"`
	Destination  string `json:"destination"`
	DocType      string `json:"docType,omitempty"`
	Summary      string `json:"summary,omitempty"`
	AcceptedAt   string `json:"acceptedAt,omitempty"`
}

type acceptedResponse struct {
	Items []acceptedDTO `json:"items"`
	Total int           `json:"total"`
}

// handleAPIAccepted lists the documents docifier moved for the user, newest
// first, a page at a time (?limit=, ?offset=).
func (s *Server) handleAPIAccepted(w http.ResponseWriter, r *http.Request) {
	user, _ := s.userOf(r)
	limit, offset := 10, 0
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 {
		limit = min(v, 200)
	}
	if v, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && v > 0 {
		offset = v
	}
	items, total, err := s.App.DB.AcceptedItems(user, limit, offset)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	resp := acceptedResponse{Items: make([]acceptedDTO, 0, len(items)), Total: total}
	for _, it := range items {
		dto := acceptedDTO{ID: it.ID, OriginalName: it.SourcePath, Destination: it.AcceptedPath, DocType: it.DocType, Summary: it.Summary}
		if !it.AcceptedAt.IsZero() {
			dto.AcceptedAt = it.AcceptedAt.Format("2006-01-02 15:04:05")
		}
		resp.Items = append(resp.Items, dto)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAPIReject(w http.ResponseWriter, r *http.Request) {
	user, _ := s.userOf(r)
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := s.App.DB.PendingByID(user, id); err != nil {
		writeJSONError(w, http.StatusNotFound, "not found")
		return
	}
	if err := s.App.DB.ResolvePending(user, id, "rejected"); err != nil {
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
	user, u := s.userOf(r)
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	item, err := s.App.DB.PendingByID(user, id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "not found")
		return
	}

	upload := u.Upload()
	if upload == nil {
		writeJSONError(w, http.StatusConflict, "the upload folder is not available — check it in Settings")
		return
	}
	if ok, err := storage.Exists(r.Context(), upload, item.SourcePath); err != nil || !ok {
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
	if _, err := s.App.DB.MarkProcessing(user, item.SourcePath); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	go s.App.Reprocess(context.Background(), user, item.SourcePath)

	w.WriteHeader(http.StatusAccepted)
}

type reprocessAllResponse struct {
	Started int `json:"started"`
	Skipped int `json:"skipped"` // source file no longer exists
}

// handleAPIReprocessAll re-runs the pipeline for everything waiting in the
// user's review queue: ready suggestions and failed items. Rejected items are
// left alone (reprocessing those is a deliberate per-item action) and items
// already processing are skipped. All of them are marked "processing"
// before responding, so the queue shows them as such immediately, but the
// runs happen one after another in one background goroutine: the model
// server handles a single document at a time, and starting them all at
// once would only make each one slower.
func (s *Server) handleAPIReprocessAll(w http.ResponseWriter, r *http.Request) {
	user, u := s.userOf(r)
	db := s.App.DB
	upload := u.Upload()
	if upload == nil {
		writeJSONError(w, http.StatusConflict, "the upload folder is not available — check it in Settings")
		return
	}

	var paths []string
	resp := reprocessAllResponse{}
	for _, status := range []string{"pending", "error"} {
		items, err := db.PendingByStatus(user, status)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		for _, item := range items {
			if ok, err := storage.Exists(r.Context(), upload, item.SourcePath); err != nil || !ok {
				resp.Skipped++
				continue
			}
			if _, err := db.MarkProcessing(user, item.SourcePath); err != nil {
				writeJSONError(w, http.StatusInternalServerError, err.Error())
				return
			}
			paths = append(paths, item.SourcePath)
		}
	}
	resp.Started = len(paths)

	if len(paths) > 0 {
		go func() {
			for _, path := range paths {
				s.App.Reprocess(context.Background(), user, path)
			}
		}()
	}
	writeJSON(w, http.StatusOK, resp)
}

type archiveStatusDTO struct {
	Archive      string `json:"archive"`
	CatalogCount int    `json:"catalogCount"`
	Running      bool   `json:"running"`
	Full         bool   `json:"full"` // the current (or last) run re-indexes everything
	Paused       bool   `json:"paused"`
	Pausing      bool   `json:"pausing"`
	Done         int    `json:"done"`
	Total        int    `json:"total"`
	LastAdded    int    `json:"lastAdded"`
	LastDone     int    `json:"lastDone"`
	LastErr      string `json:"lastErr,omitempty"`
	LastStopped  bool   `json:"lastStopped"`
	HasRunOnce   bool   `json:"hasRunOnce"`
	StartedAt    string `json:"startedAt,omitempty"`
	FinishedAt   string `json:"finishedAt,omitempty"`

	// What the archive holds, as of the last time it was listed (by a scan or
	// a run); Scanned is false until then.
	Scanned    bool   `json:"scanned"`
	Scanning   bool   `json:"scanning"`
	ScanErr    string `json:"scanErr,omitempty"`
	ScannedAt  string `json:"scannedAt,omitempty"`
	Files      int    `json:"files"`      // documents in the archive
	Indexed    int    `json:"indexed"`    // of those, in the index
	NotIndexed int    `json:"notIndexed"` // of those, not in the index yet
	NameOnly   int    `json:"nameOnly"`   // indexed by name only, as no text could be read
}

func (s *Server) archiveStatus(user string, u *app.UserState) (archiveStatusDTO, error) {
	count, err := s.App.DB.CatalogCount(user)
	if err != nil {
		return archiveStatusDTO{}, err
	}
	st := u.Tracker.Snapshot()
	settings := u.Settings()
	cov, err := u.Tracker.Coverage(s.App.DB, user)
	if err != nil {
		return archiveStatusDTO{}, err
	}
	dto := archiveStatusDTO{
		Archive: describeFolders(settings.Archives), CatalogCount: count,
		Running: st.Running, Full: st.Mode == index.Full, Paused: st.Paused, Pausing: st.Pausing,
		Done: st.Done, Total: st.Total,
		LastAdded: st.LastAdded, LastDone: st.LastDone, LastErr: st.LastErr, LastStopped: st.LastStop, HasRunOnce: st.HasRunOnce,
		Scanned: cov.Scanned, Scanning: st.Scanning, ScanErr: st.ScanErr,
		Files: cov.Total, Indexed: cov.Indexed, NotIndexed: cov.Total - cov.Indexed, NameOnly: cov.NameOnly,
	}
	if !st.ScannedAt.IsZero() {
		dto.ScannedAt = st.ScannedAt.Format("2006-01-02 15:04:05")
	}
	if !st.StartedAt.IsZero() {
		dto.StartedAt = st.StartedAt.Format("2006-01-02 15:04:05")
	}
	if !st.FinishedAt.IsZero() {
		dto.FinishedAt = st.FinishedAt.Format("2006-01-02 15:04:05")
	}
	return dto, nil
}

// describeFolders is how the configured folders are shown to the user: the
// folder itself when there is one, otherwise each with the name it goes by.
func describeFolders(list []store.Folder) string {
	parts := make([]string, len(list))
	for i, f := range list {
		d := describeFolder(f.Kind, f.Path)
		if len(list) > 1 {
			d = f.Name + " (" + d + ")"
		}
		parts[i] = d
	}
	return strings.Join(parts, ", ")
}

// describeFolder is how a configured folder is shown to the user.
func describeFolder(kind, path string) string {
	switch kind {
	case storage.KindOwnCloud:
		if path == "" {
			return "ownCloud"
		}
		return "ownCloud: " + path
	case storage.KindLocal:
		return path
	}
	return ""
}

func (s *Server) handleAPIArchiveStatus(w http.ResponseWriter, r *http.Request) {
	user, u := s.userOf(r)
	dto, err := s.archiveStatus(user, u)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// handleAPIArchiveSync is how "training the app on a folder" is exposed in
// the UI: it (re-)scans the user's archive for files not yet in the catalog
// and indexes them, in the background. It only ever adds documents already
// filed in the archive; it doesn't read or move anything in the upload
// folder.
func (s *Server) handleAPIArchiveSync(w http.ResponseWriter, r *http.Request) {
	user, u := s.userOf(r)
	u.SyncArchive()
	dto, err := s.archiveStatus(user, u)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// handleAPIArchiveScan lists the archive again to update how many documents
// are indexed; it doesn't index anything.
func (s *Server) handleAPIArchiveScan(w http.ResponseWriter, r *http.Request) {
	user, u := s.userOf(r)
	u.ScanArchive()
	s.writeArchiveStatus(w, user, u)
}

// handleAPIArchiveIndex starts a run: {"mode": "missing"} (the default)
// indexes what is not indexed yet, {"mode": "full"} reads everything again.
func (s *Server) handleAPIArchiveIndex(w http.ResponseWriter, r *http.Request) {
	user, u := s.userOf(r)
	var in struct {
		Mode string `json:"mode"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	mode := index.Missing
	switch in.Mode {
	case "", "missing":
	case "full":
		mode = index.Full
	default:
		writeJSONError(w, http.StatusBadRequest, "mode must be \"missing\" or \"full\"")
		return
	}
	u.IndexArchive(mode)
	s.writeArchiveStatus(w, user, u)
}

// handleAPIArchiveControl pauses, resumes or stops the running indexing.
func (s *Server) handleAPIArchiveControl(w http.ResponseWriter, r *http.Request) {
	user, u := s.userOf(r)
	switch stdpath.Base(r.URL.Path) {
	case "pause":
		u.Tracker.Pause()
	case "resume":
		u.Tracker.Resume()
	case "stop":
		u.Tracker.Stop()
	}
	s.writeArchiveStatus(w, user, u)
}

func (s *Server) writeArchiveStatus(w http.ResponseWriter, user string, u *app.UserState) {
	dto, err := s.archiveStatus(user, u)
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

// dirStats walks dir and returns the total number of files and their
// combined size. A folder that can't be read counts as empty rather than
// failing the whole listing.
func dirStats(ctx context.Context, f storage.FS, dir string) (count int, size int64) {
	storage.Walk(ctx, f, dir, func(rel string, e storage.Entry) error {
		count++
		size += e.Size
		return nil
	})
	return count, size
}

// handleAPIArchiveBrowse lists the contents of a folder in the user's
// archive, powering the archive tab's file browser. For an archive on the
// server each subfolder is annotated with its recursive file count and total
// size so the UI can show "N files, X MB" without a separate round trip; in
// ownCloud that would cost a request per folder, so the numbers are left out.
// "?stats=0" leaves them out for any archive: the review cards list the files
// of the folder being typed into, and don't need the counts.
func (s *Server) handleAPIArchiveBrowse(w http.ResponseWriter, r *http.Request) {
	_, u := s.userOf(r)
	archive := u.Archive()
	if archive == nil {
		writeJSONError(w, http.StatusBadRequest, "archive folder is not configured")
		return
	}

	relPath, err := storage.Clean(r.URL.Query().Get("path"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx := r.Context()
	if e, err := archive.Stat(ctx, relPath); err != nil || !e.IsDir {
		writeJSONError(w, http.StatusBadRequest, "not a directory: "+relPath)
		return
	}
	entries, err := archive.List(ctx, relPath)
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
		if storage.IsHidden(e.Name) {
			continue
		}
		childRel := storage.Join(relPath, e.Name)
		dto := archiveEntryDTO{Name: e.Name, Path: childRel, IsDir: e.IsDir}
		if e.IsDir {
			// Counting a folder's files is cheap on this machine and a request
			// per folder in ownCloud, so only the former.
			if leaf, _ := storage.Resolve(archive, childRel); leaf.Kind() == storage.KindLocal && r.URL.Query().Get("stats") != "0" {
				dto.FileCount, dto.DirSize = dirStats(ctx, archive, childRel)
			}
		} else {
			dto.Size = e.Size
			if !e.ModTime.IsZero() {
				dto.ModTime = e.ModTime.Format("2006-01-02 15:04:05")
			}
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

// handleAPIArchiveFile serves a single file from the user's archive, either
// as an inline response (so the browser can render PDFs in a tab or iframe)
// or, with ?download=1, as an attachment. Range requests are supported so
// PDF viewers can jump around the file.
func (s *Server) handleAPIArchiveFile(w http.ResponseWriter, r *http.Request) {
	_, u := s.userOf(r)
	archive := u.Archive()
	if archive == nil {
		writeJSONError(w, http.StatusBadRequest, "archive folder is not configured")
		return
	}

	relPath, err := storage.Clean(r.URL.Query().Get("path"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if relPath == "" {
		writeJSONError(w, http.StatusBadRequest, "missing path")
		return
	}
	if e, err := archive.Stat(r.Context(), relPath); err != nil || e.IsDir {
		http.NotFound(w, r)
		return
	}
	storage.ServeFile(w, r, archive, relPath, r.URL.Query().Get("download") == "1")
}

type ownCloudDTO struct {
	URL         string `json:"url"`
	Username    string `json:"username"`
	PasswordSet bool   `json:"passwordSet"`        // the password itself is never sent back
	Password    string `json:"password,omitempty"` // only in requests
}

type modelsDTO struct {
	OllamaHost  string `json:"ollamaHost"`
	OCRHost     string `json:"ocrHost"`
	VisionModel string `json:"visionModel"`
	EmbedModel  string `json:"embedModel"`
}

// folderDTO is one upload or archive folder. With several in a list, each is
// shown under its Name (made up from the path if left empty when saving).
type folderDTO struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
	Name string `json:"name"`
}

func folderDTOs(list []store.Folder) []folderDTO {
	out := make([]folderDTO, len(list))
	for i, f := range list {
		out[i] = folderDTO{Kind: f.Kind, Path: f.Path, Name: f.Name}
	}
	return out
}

func folderInputs(list []folderDTO) []app.FolderInput {
	out := make([]app.FolderInput, len(list))
	for i, f := range list {
		out[i] = app.FolderInput{Kind: f.Kind, Path: f.Path, Name: f.Name}
	}
	return out
}

type settingsDTO struct {
	Uploads    []folderDTO `json:"uploads"`
	Archives   []folderDTO `json:"archives"`
	OwnCloud   ownCloudDTO `json:"owncloud"`
	Configured bool        `json:"configured"`
	// Problem says why a configured folder can't be used right now.
	Problem string `json:"problem,omitempty"`
	// Warning says what is still missing before anything gets processed (no
	// upload or no archive folder yet).
	Warning string `json:"warning,omitempty"`
	// LocalRoot, if set, is the only place folders on the server may be.
	LocalRoot string `json:"localRoot,omitempty"`
	// Models are set by the server's administrator and shown read-only.
	Models modelsDTO `json:"models"`
}

func (s *Server) settingsDTO(u *app.UserState) settingsDTO {
	st := u.Settings()
	localRoot, _ := s.App.LocalRootFor(u.Name())
	m := s.App.Models()
	return settingsDTO{
		Uploads:    folderDTOs(st.Uploads),
		Archives:   folderDTOs(st.Archives),
		OwnCloud:   ownCloudDTO{URL: st.OwnCloudURL, Username: st.OwnCloudUser, PasswordSet: st.OwnCloudPasswordEnc != ""},
		Configured: u.Configured(),
		Problem:    u.Problem(),
		Warning:    app.SetupWarning(st),
		LocalRoot:  localRoot,
		Models:     modelsDTO{OllamaHost: m.OllamaHost, OCRHost: m.OCRHost, VisionModel: m.VisionModel, EmbedModel: m.EmbedModel},
	}
}

func (s *Server) handleAPIGetSettings(w http.ResponseWriter, r *http.Request) {
	_, u := s.userOf(r)
	writeJSON(w, http.StatusOK, s.settingsDTO(u))
}

// handleAPIPutSettings is how a user chooses their folders (the setup wizard
// and the Settings page both post here): it validates, persists, and — via
// App.UpdateSettings — applies the change live (restarts the watcher on a
// new upload folder, re-indexes a new archive), no restart required.
func (s *Server) handleAPIPutSettings(w http.ResponseWriter, r *http.Request) {
	user, u := s.userOf(r)
	var body settingsDTO
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	_, err := s.App.UpdateSettings(r.Context(), user, app.SettingsInput{
		Uploads:          folderInputs(body.Uploads),
		Archives:         folderInputs(body.Archives),
		OwnCloudURL:      body.OwnCloud.URL,
		OwnCloudUser:     body.OwnCloud.Username,
		OwnCloudPassword: body.OwnCloud.Password,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, s.settingsDTO(u))
}

// handleAPIOllamaTags lists models already pulled on the configured Ollama
// server. Failure (e.g. Ollama not running) isn't fatal to the page.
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

type browseRequest struct {
	Kind     string      `json:"kind"`
	Path     string      `json:"path"`
	OwnCloud ownCloudDTO `json:"owncloud"`
}

// handleAPIBrowse lists the subfolders of a folder, powering the folder
// picker in the setup wizard and Settings page: folders on the server (inside
// the server's local root, if one is set) or in the user's ownCloud, using the
// connection details typed into the form — a POST, so the password isn't in a
// URL.
func (s *Server) handleAPIBrowse(w http.ResponseWriter, r *http.Request) {
	user, _ := s.userOf(r)
	var body browseRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := s.App.Browse(r.Context(), user, app.BrowseInput{
		Kind:             body.Kind,
		Path:             body.Path,
		OwnCloudURL:      body.OwnCloud.URL,
		OwnCloudUser:     body.OwnCloud.Username,
		OwnCloudPassword: body.OwnCloud.Password,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	resp := browseResponse{Path: res.Path, Parent: res.Parent, Entries: make([]browseEntry, 0, len(res.Entries))}
	for _, e := range res.Entries {
		resp.Entries = append(resp.Entries, browseEntry{Name: e.Name, Path: e.Path})
	}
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
