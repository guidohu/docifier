package index

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/net/webdav"

	"docifier/internal/ocr"
	"docifier/internal/ollama"
	"docifier/internal/storage"
	"docifier/internal/store"
)

const alice = "alice"

func localFS(t *testing.T, dir string) storage.FS {
	t.Helper()
	f, err := storage.NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// pdfWithoutEmbeddedText has an empty content stream, standing in for a
// pure scan whose only source of text is the OCR sidecar.
const pdfWithoutEmbeddedText = `%PDF-1.4
1 0 obj
<< /Type /Catalog /Pages 2 0 R >>
endobj
2 0 obj
<< /Type /Pages /Kids [3 0 R] /Count 1 >>
endobj
3 0 obj
<< /Type /Page /Parent 2 0 R /Resources << >> /MediaBox [0 0 200 200] >> /Contents 5 0 R >>
endobj
5 0 obj
<< /Length 0 >>
stream
endstream
endobj
xref
0 6
0000000000 65535 f
trailer
<< /Size 6 /Root 1 0 R >>
startxref
0
%%EOF
`

func writePDF(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func embeddingServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"embedding":[0.1,0.2,0.3]}`))
	}))
}

func TestSyncEmbedsContentFromOCRForScannedFiles(t *testing.T) {
	archiveRoot := t.TempDir()
	writePDF(t, archiveRoot, "scan.pdf", pdfWithoutEmbeddedText)

	ocrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"text":"recognized content"}`))
	}))
	defer ocrSrv.Close()
	embedSrv := embeddingServer(t)
	defer embedSrv.Close()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	added, err := Sync(context.Background(), db, alice, ollama.New(embedSrv.URL), ocr.New(ocrSrv.URL), "embed-model", 0, 100, localFS(t, archiveRoot), nil)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if added != 1 {
		t.Fatalf("expected 1 entry added, got %d", added)
	}

	all, err := db.AllCatalogEntries(alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Fatalf("expected 1 catalog entry, got %d", len(all))
	}
	if all[0].EmbeddingSource != "content" {
		t.Errorf("expected embedding_source %q, got %q", "content", all[0].EmbeddingSource)
	}
	if all[0].ContentText != "recognized content" {
		t.Errorf("expected content text from OCR, got %q", all[0].ContentText)
	}
}

func TestSyncFallsBackToPathEmbeddingWhenExtractionFails(t *testing.T) {
	archiveRoot := t.TempDir()
	writePDF(t, archiveRoot, "not-a-real.pdf", "not a pdf at all")

	ocrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"text":"should not be reached"}`))
	}))
	defer ocrSrv.Close()
	embedSrv := embeddingServer(t)
	defer embedSrv.Close()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	added, err := Sync(context.Background(), db, alice, ollama.New(embedSrv.URL), ocr.New(ocrSrv.URL), "embed-model", 0, 100, localFS(t, archiveRoot), nil)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if added != 1 {
		t.Fatalf("expected 1 entry added, got %d", added)
	}

	all, err := db.AllCatalogEntries(alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].EmbeddingSource != "path" {
		t.Fatalf("expected a path-fallback entry, got %+v", all)
	}
}

func TestSyncSkipsEntriesAlreadyHavingContentEmbedding(t *testing.T) {
	archiveRoot := t.TempDir()
	writePDF(t, archiveRoot, "scan.pdf", pdfWithoutEmbeddedText)

	ocrCalled := false
	ocrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ocrCalled = true
		w.Write([]byte(`{"text":"recognized content"}`))
	}))
	defer ocrSrv.Close()
	embedSrv := embeddingServer(t)
	defer embedSrv.Close()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.InsertCatalogEntry(alice, store.CatalogEntry{
		Path: "scan.pdf", Dir: ".", Filename: "scan.pdf",
		Embedding: []byte{1, 2, 3, 4}, EmbeddingSource: "content",
	}); err != nil {
		t.Fatal(err)
	}

	added, err := Sync(context.Background(), db, alice, ollama.New(embedSrv.URL), ocr.New(ocrSrv.URL), "embed-model", 0, 100, localFS(t, archiveRoot), nil)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if added != 0 {
		t.Errorf("expected 0 newly added entries (already catalogued), got %d", added)
	}
	if ocrCalled {
		t.Error("expected OCR not to be called for an entry that already has a content embedding")
	}
}

func TestSyncUpgradesExistingPathOnlyEntryToContent(t *testing.T) {
	archiveRoot := t.TempDir()
	writePDF(t, archiveRoot, "scan.pdf", pdfWithoutEmbeddedText)

	ocrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"text":"recognized content"}`))
	}))
	defer ocrSrv.Close()
	embedSrv := embeddingServer(t)
	defer embedSrv.Close()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.InsertCatalogEntry(alice, store.CatalogEntry{
		Path: "scan.pdf", Dir: ".", Filename: "scan.pdf",
		Embedding: []byte{1, 2, 3, 4}, EmbeddingSource: "path",
	}); err != nil {
		t.Fatal(err)
	}

	added, err := Sync(context.Background(), db, alice, ollama.New(embedSrv.URL), ocr.New(ocrSrv.URL), "embed-model", 0, 100, localFS(t, archiveRoot), nil)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if added != 0 {
		t.Errorf("expected 0 newly added entries (upgrading an existing one), got %d", added)
	}

	all, err := db.AllCatalogEntries(alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].EmbeddingSource != "content" {
		t.Fatalf("expected the existing entry upgraded to a content embedding, got %+v", all)
	}
}

// The archive can be a folder in ownCloud: its files are downloaded for
// text extraction, and the catalog stores paths relative to the folder.
func TestSyncIndexesAnOwnCloudArchive(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "Finance"), 0o755)
	writePDF(t, filepath.Join(dir, "Finance"), "20250101_Bank.pdf", pdfWithoutEmbeddedText)

	h := &webdav.Handler{Prefix: "/dav", FileSystem: webdav.Dir(dir), LockSystem: webdav.NewMemLS()}
	davSrv := httptest.NewServer(h)
	defer davSrv.Close()
	archive, err := storage.NewDAV(storage.Conn{URL: davSrv.URL + "/dav/"}, "")
	if err != nil {
		t.Fatal(err)
	}

	ocrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"text":"bank statement"}`))
	}))
	defer ocrSrv.Close()
	embedSrv := embeddingServer(t)
	defer embedSrv.Close()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	added, err := Sync(context.Background(), db, alice, ollama.New(embedSrv.URL), ocr.New(ocrSrv.URL), "embed-model", 0, 100, archive, nil)
	if err != nil || added != 1 {
		t.Fatalf("Sync = %d, %v", added, err)
	}
	all, _ := db.AllCatalogEntries(alice)
	if len(all) != 1 || all[0].Path != "Finance/20250101_Bank.pdf" || all[0].Dir != "Finance" ||
		all[0].EmbeddingSource != "content" || all[0].ContentText != "bank statement" {
		t.Errorf("catalog = %+v", all)
	}
}

func TestSyncCatalogsEachUsersArchiveSeparately(t *testing.T) {
	embedSrv := embeddingServer(t)
	defer embedSrv.Close()
	ocrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"text":""}`)) }))
	defer ocrSrv.Close()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	aliceDir, bobDir := t.TempDir(), t.TempDir()
	writePDF(t, aliceDir, "alice.pdf", "x")
	writePDF(t, bobDir, "bob.pdf", "x")
	for user, dir := range map[string]string{"alice": aliceDir, "bob": bobDir} {
		if _, err := Sync(context.Background(), db, user, ollama.New(embedSrv.URL), ocr.New(ocrSrv.URL), "m", 0, 100, localFS(t, dir), nil); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := db.AllCatalogEntries("alice")
	b, _ := db.AllCatalogEntries("bob")
	if len(a) != 1 || a[0].Path != "alice.pdf" || len(b) != 1 || b[0].Path != "bob.pdf" {
		t.Errorf("alice: %+v, bob: %+v", a, b)
	}
}
