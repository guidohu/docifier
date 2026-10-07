package review

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"docifier/internal/app"
	"docifier/internal/store"
)

func newTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	archiveDir := t.TempDir()
	a, err := app.New(db, app.Bootstrap{
		ArchiveDir:  archiveDir,
		OllamaHost:  "http://127.0.0.1:1", // unreachable; fine when unused
		EmbedModel:  "embed-model",
		VisionModel: "vision-model",
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	srv := &Server{App: a}
	return srv, archiveDir
}

func TestHandleAPIPendingListsByStatus(t *testing.T) {
	srv, _ := newTestServer(t)

	if _, err := srv.App.DB.InsertPending(store.PendingItem{SourcePath: "/upload/a.pdf", DocType: "invoice", Confidence: 0.9}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.App.DB.InsertPending(store.PendingItem{SourcePath: "/upload/b.pdf", Error: "boom"}); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/pending", nil)
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var got pendingListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got.Pending) != 1 || got.Pending[0].DocType != "invoice" {
		t.Errorf("unexpected pending: %+v", got.Pending)
	}
	if len(got.Errored) != 1 || got.Errored[0].Error != "boom" {
		t.Errorf("unexpected errored: %+v", got.Errored)
	}
}

// TestHandleAPIPendingIncludesProcessing guards the fix for files not
// appearing "immediately": a file picked up by the watcher is visible in
// the queue the instant MarkProcessing runs, not only once the (possibly
// minutes-long) pipeline finishes.
func TestHandleAPIPendingIncludesProcessing(t *testing.T) {
	srv, _ := newTestServer(t)

	if _, err := srv.App.DB.MarkProcessing("/upload/c.pdf"); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/pending", nil)
	srv.Handler().ServeHTTP(rec, req)

	var got pendingListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Processing) != 1 || got.Processing[0].SourcePath != "/upload/c.pdf" {
		t.Errorf("unexpected processing: %+v", got.Processing)
	}
	if len(got.Pending) != 0 || len(got.Errored) != 0 {
		t.Errorf("expected a processing-only item to not also appear in pending/errored: %+v", got)
	}
}

// TestHandleAPIPendingSurfacesStageProgress guards the "busy and making
// progress" feature end-to-end through the API the frontend polls: a
// processing item's current stage and in-stage detail must be visible,
// not just a bare "processing" status.
func TestHandleAPIPendingSurfacesStageProgress(t *testing.T) {
	srv, _ := newTestServer(t)

	if _, err := srv.App.DB.MarkProcessing("/upload/c.pdf"); err != nil {
		t.Fatal(err)
	}
	if err := srv.App.DB.SetStage("/upload/c.pdf", "extract", "140 tokens generated (12s)", 0.34, `{"full_text": "Dear...`); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/pending", nil)
	srv.Handler().ServeHTTP(rec, req)

	var got pendingListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Processing) != 1 {
		t.Fatalf("expected 1 processing item, got %+v", got.Processing)
	}
	if got.Processing[0].Stage != "extract" || got.Processing[0].StageDetail != "140 tokens generated (12s)" {
		t.Errorf("unexpected stage/detail: %+v", got.Processing[0])
	}
	if got.Processing[0].StageProgress != 0.34 {
		t.Errorf("expected stageProgress 0.34, got %v", got.Processing[0].StageProgress)
	}
	if got.Processing[0].StageOutput != `{"full_text": "Dear...` {
		t.Errorf("expected the live stageOutput, got %q", got.Processing[0].StageOutput)
	}
}

func TestHandleAPIAcceptMovesFileAndRecordsCorrection(t *testing.T) {
	srv, archiveDir := newTestServer(t)

	uploadDir := t.TempDir()
	src := filepath.Join(uploadDir, "scan.pdf")
	if err := os.WriteFile(src, []byte("pdf bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	id, err := srv.App.DB.InsertPending(store.PendingItem{
		SourcePath: src, DocType: "invoice", SuggestedDir: "Finance", SuggestedFilename: "guess.pdf",
		ExtractedText: "some invoice text",
	})
	if err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(acceptRequest{Dir: "Finance/Invoices", Filename: "2026-01-01_Acme.pdf"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/pending/"+itoa(id)+"/accept", bytes.NewReader(body))
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != 204 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	dest := filepath.Join(archiveDir, "Finance/Invoices", "2026-01-01_Acme.pdf")
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("expected file moved to %s: %v", dest, err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Errorf("expected source removed, stat err = %v", err)
	}

	corrections, err := srv.App.DB.AllCorrections()
	if err != nil {
		t.Fatal(err)
	}
	if len(corrections) != 1 || corrections[0].FinalFilename != "2026-01-01_Acme.pdf" {
		t.Errorf("expected a correction recorded, got %+v", corrections)
	}

	item, err := srv.App.DB.PendingByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != "accepted" {
		t.Errorf("expected status accepted, got %q", item.Status)
	}
}

func TestHandleAPIPendingFileServesSourcePDF(t *testing.T) {
	srv, _ := newTestServer(t)

	src := filepath.Join(t.TempDir(), "scan.pdf")
	if err := os.WriteFile(src, []byte("%PDF-1.4 fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := srv.App.DB.InsertPending(store.PendingItem{SourcePath: src})
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/pending/"+itoa(id)+"/file", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "%PDF-1.4 fake" {
		t.Errorf("unexpected body %q", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Errorf("content-type = %q, want application/pdf", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "inline") {
		t.Errorf("content-disposition = %q, want inline", cd)
	}
}

func TestHandleAPIPendingFileNotFound(t *testing.T) {
	srv, _ := newTestServer(t)

	id, err := srv.App.DB.InsertPending(store.PendingItem{SourcePath: filepath.Join(t.TempDir(), "gone.pdf")})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/pending/999/file", "/api/pending/" + itoa(id) + "/file"} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 404 {
			t.Errorf("%s: status = %d, want 404", path, rec.Code)
		}
	}
}

func TestHandleAPIAcceptConflictWhenDestExists(t *testing.T) {
	srv, archiveDir := newTestServer(t)

	uploadDir := t.TempDir()
	src := filepath.Join(uploadDir, "scan.pdf")
	os.WriteFile(src, []byte("pdf bytes"), 0o644)

	if err := os.MkdirAll(filepath.Join(archiveDir, "Finance"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(archiveDir, "Finance", "taken.pdf"), []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}

	id, err := srv.App.DB.InsertPending(store.PendingItem{SourcePath: src})
	if err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(acceptRequest{Dir: "Finance", Filename: "taken.pdf"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/pending/"+itoa(id)+"/accept", bytes.NewReader(body))
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != 409 {
		t.Fatalf("expected 409 conflict, got %d (%s)", rec.Code, rec.Body.String())
	}
	// Source must be left untouched so the user can retry.
	if _, err := os.Stat(src); err != nil {
		t.Errorf("expected source file to remain after conflict: %v", err)
	}
}

func TestHandleAPIReject(t *testing.T) {
	srv, _ := newTestServer(t)

	id, err := srv.App.DB.InsertPending(store.PendingItem{SourcePath: "/upload/a.pdf"})
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/pending/"+itoa(id)+"/reject", nil)
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != 204 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	item, err := srv.App.DB.PendingByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != "rejected" {
		t.Errorf("expected status rejected, got %q", item.Status)
	}
}

func TestHandleAPIRetryTriggersReprocessing(t *testing.T) {
	srv, _ := newTestServer(t)

	src := filepath.Join(t.TempDir(), "scan.pdf")
	if err := os.WriteFile(src, []byte("%PDF-1.4"), 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := srv.App.DB.InsertPending(store.PendingItem{SourcePath: src, Error: "boom", ErrorStage: "extract"})
	if err != nil {
		t.Fatal(err)
	}

	reprocessed := make(chan string, 1)
	srv.App.SetHandler(func(ctx context.Context, path string) { reprocessed <- path })

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/pending/"+itoa(id)+"/retry", nil)
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	select {
	case got := <-reprocessed:
		if got != src {
			t.Errorf("got %s, want %s", got, src)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected retry to trigger reprocessing of the source file")
	}
}

func TestHandleAPIRetryReprocessesPendingSuggestion(t *testing.T) {
	srv, _ := newTestServer(t)

	src := filepath.Join(t.TempDir(), "scan.pdf")
	if err := os.WriteFile(src, []byte("%PDF-1.4"), 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := srv.App.DB.InsertPending(store.PendingItem{SourcePath: src, DocType: "invoice", SuggestedDir: "Wrong"})
	if err != nil {
		t.Fatal(err)
	}

	reprocessed := make(chan string, 2)
	srv.App.SetHandler(func(ctx context.Context, path string) { reprocessed <- path })

	post := func() int {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/pending/"+itoa(id)+"/retry", nil))
		return rec.Code
	}
	if code := post(); code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", code)
	}
	select {
	case <-reprocessed:
	case <-time.After(3 * time.Second):
		t.Fatal("expected reprocessing to start")
	}

	// The row is already "processing" by the time the response returns...
	item, err := srv.App.DB.PendingByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != "processing" {
		t.Errorf("status = %q, want processing", item.Status)
	}
	// ...so a second click while it runs is rejected instead of racing.
	if code := post(); code != http.StatusConflict {
		t.Errorf("second retry status = %d, want 409", code)
	}
	select {
	case <-reprocessed:
		t.Error("second retry must not start another run")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestRejectedItemsListedAndReprocessable(t *testing.T) {
	srv, _ := newTestServer(t)

	src := filepath.Join(t.TempDir(), "scan.pdf")
	if err := os.WriteFile(src, []byte("%PDF-1.4"), 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := srv.App.DB.InsertPending(store.PendingItem{SourcePath: src, DocType: "invoice"})
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/pending/"+itoa(id)+"/reject", nil))
	if rec.Code != 204 {
		t.Fatalf("reject status = %d", rec.Code)
	}

	list := func() pendingListResponse {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/pending", nil))
		var got pendingListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := list()
	if len(got.Pending) != 0 || len(got.Rejected) != 1 || got.Rejected[0].ID != id {
		t.Fatalf("expected the item under rejected only, got %+v", got)
	}

	reprocessed := make(chan string, 1)
	srv.App.SetHandler(func(ctx context.Context, path string) { reprocessed <- path })
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/pending/"+itoa(id)+"/retry", nil))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("retry status = %d, body = %s", rec.Code, rec.Body.String())
	}
	select {
	case <-reprocessed:
	case <-time.After(3 * time.Second):
		t.Fatal("expected reprocessing to start")
	}
	got = list()
	if len(got.Rejected) != 0 || len(got.Processing) != 1 {
		t.Errorf("expected the item to move from rejected to processing, got %+v", got)
	}
}

func TestHandleAPIRetryFailsWhenSourceFileGone(t *testing.T) {
	srv, _ := newTestServer(t)

	id, err := srv.App.DB.InsertPending(store.PendingItem{
		SourcePath: filepath.Join(t.TempDir(), "gone.pdf"), Error: "boom",
	})
	if err != nil {
		t.Fatal(err)
	}

	called := make(chan string, 1)
	srv.App.SetHandler(func(ctx context.Context, path string) { called <- path })

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/pending/"+itoa(id)+"/retry", nil)
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for a missing source file, got %d (%s)", rec.Code, rec.Body.String())
	}

	select {
	case p := <-called:
		t.Fatalf("should not have triggered reprocessing of a missing file, got %s", p)
	case <-time.After(300 * time.Millisecond):
		// expected
	}
}

func TestHandleAPIRetryNotFound(t *testing.T) {
	srv, _ := newTestServer(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/pending/999/retry", nil)
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
}

func TestPendingDTOIncludesErrorStageAndCreatedAt(t *testing.T) {
	srv, _ := newTestServer(t)

	if _, err := srv.App.DB.InsertPending(store.PendingItem{
		SourcePath: "/upload/a.pdf", Error: "ollama returned an empty response", ErrorStage: "extract",
	}); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/pending", nil)
	srv.Handler().ServeHTTP(rec, req)

	var got pendingListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Errored) != 1 {
		t.Fatalf("expected 1 errored item, got %+v", got.Errored)
	}
	if got.Errored[0].ErrorStage != "extract" {
		t.Errorf("expected errorStage %q, got %q", "extract", got.Errored[0].ErrorStage)
	}
	if got.Errored[0].CreatedAt == "" {
		t.Error("expected a non-empty createdAt")
	}
}

func TestHandleAPIArchiveStatusAndSync(t *testing.T) {
	srv, _ := newTestServer(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/archive/status", nil)
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var status archiveStatusDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.CatalogCount != 0 || status.Running {
		t.Errorf("unexpected initial status: %+v", status)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/archive/sync", nil)
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("sync status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestSPAFallbackServesIndexForUnknownPath(t *testing.T) {
	srv, _ := newTestServer(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/archive", nil)
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct == "" {
		t.Error("expected a Content-Type header for the SPA fallback")
	}
}

func itoa(id int64) string {
	return strconv.FormatInt(id, 10)
}

func TestHandleAPIGetSettingsReflectsConfiguredState(t *testing.T) {
	srv, archiveDir := newTestServer(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/settings", nil)
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var got settingsDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ArchiveDir != archiveDir {
		t.Errorf("expected archiveDir %q, got %+v", archiveDir, got)
	}
	// newTestServer seeds an archive dir but never an upload dir, so the
	// app should report itself as not yet configured — this is exactly
	// the signal the frontend uses to show the setup wizard.
	if got.Configured {
		t.Error("expected configured=false without an upload dir")
	}
}

func TestHandleAPIPutSettingsAppliesChangeAndBecomesConfigured(t *testing.T) {
	srv, archiveDir := newTestServer(t)
	uploadDir := t.TempDir()

	body, _ := json.Marshal(settingsDTO{
		UploadDir: uploadDir, ArchiveDir: archiveDir,
		OllamaHost: "http://127.0.0.1:1", VisionModel: "v", EmbedModel: "e",
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("PUT", "/api/settings", bytes.NewReader(body))
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var got settingsDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Configured {
		t.Errorf("expected configured=true after setting upload dir, got %+v", got)
	}

	// Must be reflected by a fresh GET too, not just the PUT response.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/settings", nil)
	srv.Handler().ServeHTTP(rec, req)
	var got2 settingsDTO
	json.Unmarshal(rec.Body.Bytes(), &got2)
	if got2.UploadDir != uploadDir {
		t.Errorf("expected GET to reflect saved upload dir, got %+v", got2)
	}
}

func TestHandleAPIPutSettingsRejectsNonexistentArchiveDir(t *testing.T) {
	srv, _ := newTestServer(t)

	body, _ := json.Marshal(settingsDTO{
		UploadDir: t.TempDir(), ArchiveDir: "/definitely/does/not/exist",
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("PUT", "/api/settings", bytes.NewReader(body))
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != 400 {
		t.Fatalf("expected 400 for a missing archive dir, got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestHandleAPIBrowseListsSubdirectories(t *testing.T) {
	srv, _ := newTestServer(t)

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "Finance"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "Health"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "not-a-dir.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/browse?path="+root, nil)
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var got browseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Entries) != 2 {
		t.Fatalf("expected 2 subdirectories (files filtered out), got %+v", got.Entries)
	}
	if got.Entries[0].Name != "Finance" || got.Entries[1].Name != "Health" {
		t.Errorf("expected alphabetically sorted dirs, got %+v", got.Entries)
	}
	if got.Parent == "" {
		t.Error("expected a parent path for a non-root directory")
	}
}

// TestHandleAPIBrowseEmptyDirReturnsEmptyArrayNotNull guards against a real
// bug: an empty []browseEntry zero value serializes to JSON "null", and the
// frontend does `current.entries.length` without a nil guard, which threw
// and crashed the folder picker when browsing into any directory with no
// subdirectories.
func TestHandleAPIBrowseEmptyDirReturnsEmptyArrayNotNull(t *testing.T) {
	srv, _ := newTestServer(t)
	empty := t.TempDir()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/browse?path="+empty, nil)
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	body := rec.Body.String()
	if strings.Contains(body, `"entries":null`) {
		t.Fatalf("entries serialized as null, not []: %s", body)
	}
	if !strings.Contains(body, `"entries":[]`) {
		t.Fatalf("expected entries:[] in response, got: %s", body)
	}
}

func TestHandleAPIBrowseRejectsNonDirectory(t *testing.T) {
	srv, _ := newTestServer(t)
	file := filepath.Join(t.TempDir(), "f.txt")
	os.WriteFile(file, []byte("x"), 0o644)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/browse?path="+file, nil)
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != 400 {
		t.Fatalf("expected 400 for a non-directory path, got %d", rec.Code)
	}
}
