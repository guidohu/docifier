package index

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/webdav"

	"docifier/internal/ocr"
	"docifier/internal/ollama"
	"docifier/internal/storage"
	"docifier/internal/store"
	"docifier/internal/timing"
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
		w.Write([]byte(`{"texts":["recognized content"]}`))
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

	// How long each step took is kept for the file.
	stats, err := db.ProcessingInDir(alice, store.StatsIndex, "")
	if err != nil {
		t.Fatal(err)
	}
	st, ok := stats["scan.pdf"]
	if !ok || st.Pages != 1 || st.OCRPages != 1 {
		t.Fatalf("statistics: %+v", stats)
	}
	var names []string
	for _, step := range st.Steps {
		names = append(names, step.Name)
	}
	if got := strings.Join(names, ","); got != "fetch,render,ocr,embed,save" {
		t.Errorf("steps = %s", got)
	}
}

func TestSyncFallsBackToPathEmbeddingWhenExtractionFails(t *testing.T) {
	archiveRoot := t.TempDir()
	writePDF(t, archiveRoot, "not-a-real.pdf", "not a pdf at all")

	ocrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"texts":["should not be reached"]}`))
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
		w.Write([]byte(`{"texts":["recognized content"]}`))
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
		w.Write([]byte(`{"texts":["recognized content"]}`))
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
		w.Write([]byte(`{"texts":["bank statement"]}`))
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
	ocrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"texts":[""]}`)) }))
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

func relsOf(files []scannedFile) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.rel
	}
	return out
}

func TestBreadthFirstTakesOneDocumentPerFolderPerRound(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	files := []scannedFile{
		{"a/1.pdf", day(1)}, {"a/2.pdf", day(3)}, {"a/3.pdf", day(2)},
		{"b/1.pdf", day(1)},
		{"c/1.pdf", day(5)}, {"c/2.pdf", day(4)},
	}

	got := relsOf(breadthFirst(files, nil))
	// Round by round, folders in walk order; newest first within a folder.
	want := []string{"a/2.pdf", "b/1.pdf", "c/1.pdf", "a/3.pdf", "c/2.pdf", "a/1.pdf"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestBreadthFirstPutsAlreadyCoveredFoldersLast(t *testing.T) {
	files := []scannedFile{{rel: "a/1.pdf"}, {rel: "a/2.pdf"}, {rel: "b/1.pdf"}, {rel: "c/1.pdf"}}

	// a already has one indexed document, so its first missing one waits
	// until the uncovered folders got theirs.
	got := relsOf(breadthFirst(files, map[string]int{"a": 1}))
	want := []string{"b/1.pdf", "c/1.pdf", "a/1.pdf", "a/2.pdf"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestRunIndexesBreadthFirstAcrossFolders(t *testing.T) {
	archiveRoot := t.TempDir()
	for _, dir := range []string{"Bank", "Health", "Tax"} {
		if err := os.MkdirAll(filepath.Join(archiveRoot, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writePDF(t, archiveRoot, "Bank/b1.pdf", pdfWithoutEmbeddedText)
	writePDF(t, archiveRoot, "Bank/b2.pdf", pdfWithoutEmbeddedText)
	writePDF(t, archiveRoot, "Bank/b3.pdf", pdfWithoutEmbeddedText)
	writePDF(t, archiveRoot, "Health/h1.pdf", pdfWithoutEmbeddedText)
	writePDF(t, archiveRoot, "Tax/t1.pdf", pdfWithoutEmbeddedText)
	writePDF(t, archiveRoot, "Tax/t2.pdf", pdfWithoutEmbeddedText)
	// Same timestamps everywhere, so within a folder walk (name) order holds.
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	filepath.Walk(archiveRoot, func(p string, _ os.FileInfo, _ error) error { return os.Chtimes(p, stamp, stamp) })

	ocrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"texts":["recognized content"]}`))
	}))
	defer ocrSrv.Close()
	embedSrv := embeddingServer(t)
	defer embedSrv.Close()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var started []string
	_, err = Run(context.Background(), db, alice, ollama.New(embedSrv.URL), ocr.New(ocrSrv.URL), "embed-model", 0, 100, localFS(t, archiveRoot), Hooks{
		Started: func(rel string, _ *timing.Recorder) { started = append(started, rel) },
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{"Bank/b1.pdf", "Health/h1.pdf", "Tax/t1.pdf", "Bank/b2.pdf", "Tax/t2.pdf", "Bank/b3.pdf"}
	if !reflect.DeepEqual(started, want) {
		t.Errorf("indexing order = %v, want %v", started, want)
	}
}

func TestScanListsOnlyPDFs(t *testing.T) {
	archiveRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(archiveRoot, "Media"), 0o755); err != nil {
		t.Fatal(err)
	}
	writePDF(t, archiveRoot, "invoice.pdf", pdfWithoutEmbeddedText)
	writePDF(t, archiveRoot, "LETTER.PDF", pdfWithoutEmbeddedText)
	writePDF(t, archiveRoot, "budget.xlsx", "spreadsheet")
	writePDF(t, archiveRoot, "notes.txt", "text")
	writePDF(t, archiveRoot, filepath.Join("Media", "holiday.mp4"), "video")
	writePDF(t, archiveRoot, filepath.Join("Media", "photo.jpg"), "image")

	paths, err := Scan(context.Background(), localFS(t, archiveRoot))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"LETTER.PDF", "invoice.pdf"}; strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Fatalf("Scan = %v, want %v", paths, want)
	}
}
