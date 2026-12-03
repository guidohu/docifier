package review

// Editing documents in the inbox before they are filed: deleting pages
// (the empty backs of a duplex scan, say) and combining several scans into
// one document. The file in the inbox folder is changed in place, in one
// step, and only if it is still the one that was read.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"docifier/internal/pdfdoc"
	"docifier/internal/storage"
	"docifier/internal/store"
)

// maxEditBytes bounds a document read into memory to be edited; scans are
// a few MB.
const maxEditBytes = 256 << 20

// maxCombine bounds how many documents one combine joins.
const maxCombine = 50

// editBlocked says why a queue item's file can't be edited right now, or ""
// if it can: not while it is being read (the pipeline is using the file and
// may replace it itself), and not once filed (the file is in the archive).
func editBlocked(item *store.PendingItem) string {
	switch item.Status {
	case "processing":
		return "this document is being read right now — wait until it's done"
	case "accepted":
		return "this document has already been filed"
	}
	if !storage.IsPDF(item.SourcePath) {
		return "only PDF documents can be edited"
	}
	return ""
}

// readSource reads a file of the inbox folder into memory, along with what
// it looked like (to replace it only if it hasn't changed since).
func readSource(ctx context.Context, upload storage.FS, rel string) ([]byte, storage.Entry, error) {
	e, err := upload.Stat(ctx, rel)
	if err != nil {
		return nil, e, err
	}
	if e.IsDir {
		return nil, e, fmt.Errorf("%s is a folder", rel)
	}
	if e.Size > maxEditBytes {
		return nil, e, fmt.Errorf("%s is too large to edit", rel)
	}
	rc, err := upload.Open(ctx, rel)
	if err != nil {
		return nil, e, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxEditBytes+1))
	if err != nil {
		return nil, e, err
	}
	return data, e, nil
}

type deletePagesRequest struct {
	Pages []int `json:"pages"` // 1-based
}

// handleAPIDeletePages deletes pages from a document in the inbox. Its
// suggestion stays (an empty page changes nothing about where it goes); the
// list thumbnail is redrawn when the first page went.
func (s *Server) handleAPIDeletePages(w http.ResponseWriter, r *http.Request) {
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
	var body deletePagesRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Pages) == 0 {
		writeJSONError(w, http.StatusBadRequest, `invalid request body: want {"pages": [1, ...]}`)
		return
	}
	if msg := editBlocked(item); msg != "" {
		writeJSONError(w, http.StatusConflict, msg)
		return
	}
	upload := u.Upload()
	if upload == nil {
		writeJSONError(w, http.StatusConflict, "the inbox folder is not available — check it in Settings")
		return
	}

	ctx := r.Context()
	data, before, err := readSource(ctx, upload, item.SourcePath)
	if err != nil {
		writeJSONError(w, http.StatusConflict, "read the document: "+err.Error())
		return
	}
	edited, err := pdfdoc.RemovePages(ctx, data, body.Pages)
	switch {
	case errors.Is(err, pdfdoc.ErrNoPagesLeft):
		writeJSONError(w, http.StatusBadRequest, "a document needs at least one page — to get rid of all of it, delete the document")
		return
	case errors.Is(err, pdfdoc.ErrNoSuchPage):
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	case err != nil:
		writeJSONError(w, http.StatusUnprocessableEntity, "the pages could not be deleted: "+err.Error())
		return
	}
	if err := storage.ReplaceIfUnchanged(ctx, upload, item.SourcePath, before, edited); err != nil {
		if errors.Is(err, storage.ErrChanged) {
			writeJSONError(w, http.StatusConflict, "the file changed in the meantime — try again")
			return
		}
		writeJSONError(w, http.StatusBadGateway, "save the document: "+err.Error())
		return
	}

	firstGone := false
	for _, p := range body.Pages {
		firstGone = firstGone || p == 1
	}
	if firstGone {
		if err := s.redrawThumbnail(user, id, edited); err != nil {
			log.Printf("thumbnail of pending %d after deleting pages: %v", id, err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// redrawThumbnail renders the first page of data as the item's thumbnail,
// as the pipeline does.
func (s *Server) redrawThumbnail(user string, id int64, data []byte) error {
	dir, err := os.MkdirTemp("", "docifier-thumb-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "doc.pdf")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	dpi := s.App.RenderDPI()
	if dpi <= 0 {
		dpi = 100
	}
	pngs, err := pdfdoc.Render(path, dpi, []int{0})
	if err != nil {
		return err
	}
	return s.App.DB.SetPendingThumbnail(user, id, pngs[0])
}

type combineRequest struct {
	IDs []int64 `json:"ids"` // in the order their pages are joined
}

type combineResponse struct {
	// ID is the combined document: the first one's queue item, now being
	// read again.
	ID int64 `json:"id"`
	// Failed counts the other documents whose file could not be deleted
	// after combining; Error is the first such failure.
	Failed int    `json:"failed,omitempty"`
	Error  string `json:"error,omitempty"`
}

// handleAPICombine joins several documents of the inbox into one: their
// pages, in the order given, replace the first one's file, the other files
// are deleted, and the combined document is read again for a new
// suggestion. Nothing is lost on failure: the other files are deleted only
// once the combined one is saved.
func (s *Server) handleAPICombine(w http.ResponseWriter, r *http.Request) {
	user, u := s.userOf(r)
	var body combineRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, `invalid request body: want {"ids": [1, 2, ...]}`)
		return
	}
	seen := map[int64]bool{}
	for _, id := range body.IDs {
		if seen[id] {
			writeJSONError(w, http.StatusBadRequest, "a document is listed twice")
			return
		}
		seen[id] = true
	}
	if len(body.IDs) < 2 || len(body.IDs) > maxCombine {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("choose between 2 and %d documents to combine", maxCombine))
		return
	}

	db := s.App.DB
	items := make([]*store.PendingItem, len(body.IDs))
	for i, id := range body.IDs {
		item, err := db.PendingByID(user, id)
		if err != nil {
			writeJSONError(w, http.StatusNotFound, "not found")
			return
		}
		if msg := editBlocked(item); msg != "" {
			writeJSONError(w, http.StatusConflict, item.SourcePath+": "+msg)
			return
		}
		items[i] = item
	}
	upload := u.Upload()
	if upload == nil {
		writeJSONError(w, http.StatusConflict, "the inbox folder is not available — check it in Settings")
		return
	}

	ctx := r.Context()
	docs := make([][]byte, len(items))
	var first storage.Entry
	for i, item := range items {
		data, e, err := readSource(ctx, upload, item.SourcePath)
		if err != nil {
			writeJSONError(w, http.StatusConflict, "read "+item.SourcePath+": "+err.Error())
			return
		}
		docs[i] = data
		if i == 0 {
			first = e
		}
	}
	merged, err := pdfdoc.Merge(ctx, docs)
	if err != nil {
		writeJSONError(w, http.StatusUnprocessableEntity, "the documents could not be combined: "+err.Error())
		return
	}
	target := items[0]
	if err := storage.ReplaceIfUnchanged(ctx, upload, target.SourcePath, first, merged); err != nil {
		if errors.Is(err, storage.ErrChanged) {
			writeJSONError(w, http.StatusConflict, target.SourcePath+" changed in the meantime — try again")
			return
		}
		writeJSONError(w, http.StatusBadGateway, "save the combined document: "+err.Error())
		return
	}

	// From here on the combined file holds everything; what is left is
	// tidying up, which reports failures but goes on.
	resp := combineResponse{ID: target.ID}
	if _, err := db.MarkProcessing(user, target.SourcePath); err != nil {
		log.Printf("combine: mark %s processing: %v", target.SourcePath, err)
	}
	for _, item := range items[1:] {
		if err := upload.Remove(ctx, item.SourcePath); err != nil && !errors.Is(err, storage.ErrNotExist) {
			resp.Failed++
			if resp.Error == "" {
				resp.Error = fmt.Sprintf("%s is now part of %s, but could not be deleted: %v", item.SourcePath, target.SourcePath, err)
			}
			continue
		}
		if _, err := db.DeletePending(user, item.ID); err != nil {
			log.Printf("combine: forget pending %d: %v", item.ID, err)
		}
	}
	go s.App.Reprocess(context.Background(), user, target.SourcePath)
	writeJSON(w, http.StatusOK, resp)
}

