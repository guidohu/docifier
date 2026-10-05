package review

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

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
