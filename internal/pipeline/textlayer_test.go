package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"docifier/internal/app"
	"docifier/internal/config"
	"docifier/internal/ocr"
	"docifier/internal/secret"
	"docifier/internal/store"
	"docifier/internal/timing"
)

// scannedPDFPages is a PDF of n empty pages with no text layer, so every
// page goes to OCR.
func scannedPDFPages(n int) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n2 0 obj\n<< /Type /Pages /Kids [")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "%d 0 R ", 10+i)
	}
	fmt.Fprintf(&b, "] /Count %d >>\nendobj\n", n)
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "%d 0 obj\n<< /Type /Page /Parent 2 0 R /Resources << >> /MediaBox [0 0 200 200] /Contents 3 0 R >>\nendobj\n", 10+i)
	}
	b.WriteString("3 0 obj\n<< /Length 0 >>\nstream\nendstream\nendobj\ntrailer\n<< /Root 1 0 R >>\n%%EOF\n")
	return b.Bytes()
}

// fakeOCR is the OCR sidecar: every page reads as one line of text, and
// /pdf/text-layer answers with layerStatus (and, for 200, the PDF it got
// with a marker appended).
type fakeOCR struct {
	layerStatus int

	mu          sync.Mutex
	batches     []int // pages per /ocr/batch call
	layerPages  []int // page indexes sent to /pdf/text-layer
	layerCalled bool
}

func (f *fakeOCR) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/ocr/batch":
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		n := len(r.MultipartForm.File["files"])
		f.mu.Lock()
		f.batches = append(f.batches, n)
		f.mu.Unlock()
		resp := struct {
			Texts []string   `json:"texts"`
			Pages []ocr.Page `json:"pages"`
		}{}
		for i := 0; i < n; i++ {
			text := "Invoice from ACME, 3 March 2026"
			resp.Texts = append(resp.Texts, text)
			resp.Pages = append(resp.Pages, ocr.Page{Text: text, Width: 100, Height: 100, Lines: []ocr.Line{{Text: text, BBox: [4]float64{10, 10, 90, 20}}}})
		}
		json.NewEncoder(w).Encode(resp)
	case "/pdf/text-layer":
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		var layout struct {
			Pages []ocr.LayerPage `json:"pages"`
		}
		if err := json.Unmarshal([]byte(r.FormValue("layout")), &layout); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		f.mu.Lock()
		f.layerCalled = true
		for _, p := range layout.Pages {
			f.layerPages = append(f.layerPages, p.Index)
		}
		f.mu.Unlock()
		if f.layerStatus != http.StatusOK {
			w.WriteHeader(f.layerStatus)
			w.Write([]byte(`{"detail":"the PDF is encrypted"}`))
			return
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		var out bytes.Buffer
		out.ReadFrom(file)
		out.WriteString("% searchable\n")
		w.Write(out.Bytes())
	default:
		http.NotFound(w, r)
	}
}

// textLayerSetup is a pipeline for alice with the given OCR sidecar, her
// inbox holding scan.pdf (pages pages), and the text layer set to on.
func textLayerSetup(t *testing.T, ocrSrv http.Handler, pages int, on bool) (p *Pipeline, db *store.DB, scan string, original []byte) {
	t.Helper()
	o := httptest.NewServer(ocrSrv)
	t.Cleanup(o.Close)
	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/embeddings":
			w.Write([]byte(`{"embedding":[0.1,0.2,0.3]}`))
		case "/api/chat":
			w.Write([]byte(`{"message":{"content":"{\"suggested_dir\":\"Invoices\",\"suggested_filename\":\"acme.pdf\",\"name\":\"acme\",\"summary\":\"An invoice\"}"},"done":true}` + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ollamaSrv.Close)

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, err := secret.FromPassphrase("test")
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(db, app.Options{
		Models: app.Models{OllamaHost: ollamaSrv.URL, OCRHost: o.URL, VisionModel: "v", EmbedModel: "e"},
		Box:    box,
	})
	if err != nil {
		t.Fatal(err)
	}
	upload, archive := t.TempDir(), t.TempDir()
	if _, err := a.UpdateSettings(context.Background(), alice, app.SettingsInput{
		Uploads:  []app.FolderInput{{Kind: "local", Path: upload}},
		Archives: []app.FolderInput{{Kind: "local", Path: archive}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetTextLayer(alice, on); err != nil {
		t.Fatal(err)
	}
	original = scannedPDFPages(pages)
	scan = filepath.Join(upload, "scan.pdf")
	if err := os.WriteFile(scan, original, 0o640); err != nil {
		t.Fatal(err)
	}
	p = &Pipeline{App: a, Cfg: &config.Config{MaxPagesForVision: 2, RenderDPI: 50, TopKNeighbors: 5, TopKCorrections: 3, MaxDirCandidates: 3}}
	return p, db, scan, original
}

func requireQueued(t *testing.T, db *store.DB) {
	t.Helper()
	if items, err := db.PendingByStatus(alice, "pending"); err != nil || len(items) != 1 {
		errs, _ := db.PendingByStatus(alice, "error")
		t.Fatalf("expected the document in the review queue, got %v (%v); errors: %+v", items, err, errs)
	}
}

func TestTextLayerIsWrittenIntoTheInboxFile(t *testing.T) {
	f := &fakeOCR{layerStatus: http.StatusOK}
	p, db, scan, original := textLayerSetup(t, f, 5, true)

	p.Process(context.Background(), alice, "scan.pdf")
	requireQueued(t, db)

	// The first two pages are read for the suggestion, the other three only
	// for the text layer; every page gets one.
	if fmt.Sprint(f.batches) != "[2 3]" {
		t.Errorf("OCR batches = %v, want [2 3]", f.batches)
	}
	if fmt.Sprint(f.layerPages) != "[0 1 2 3 4]" {
		t.Errorf("text layer pages = %v, want [0 1 2 3 4]", f.layerPages)
	}
	got, err := os.ReadFile(scan)
	if err != nil {
		t.Fatal(err)
	}
	if want := string(original) + "% searchable\n"; string(got) != want {
		t.Errorf("the inbox file should be the searchable version, got %d bytes", len(got))
	}
	if info, _ := os.Stat(scan); info.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want the original 0640", info.Mode().Perm())
	}
	if entries, _ := os.ReadDir(filepath.Dir(scan)); len(entries) != 1 {
		t.Errorf("only the scan should be in the inbox, got %v", entries)
	}

	stats, err := db.ProcessingInDir(alice, store.StatsReview, "")
	if err != nil {
		t.Fatal(err)
	}
	var steps []string
	for _, s := range stats["scan.pdf"].Steps {
		steps = append(steps, s.Name)
	}
	if !slices.Contains(steps, timing.TextLayer) {
		t.Errorf("steps %v should include %s", steps, timing.TextLayer)
	}
	// The suggestion's page counts are about the pages read for it.
	if st := stats["scan.pdf"]; st.Pages != 2 || st.OCRPages != 2 {
		t.Errorf("pages = %d/%d, want 2/2", st.Pages, st.OCRPages)
	}
}

func TestTextLayerOffLeavesTheFileAlone(t *testing.T) {
	f := &fakeOCR{layerStatus: http.StatusOK}
	p, db, scan, original := textLayerSetup(t, f, 5, false)

	p.Process(context.Background(), alice, "scan.pdf")
	requireQueued(t, db)

	if f.layerCalled {
		t.Error("the text layer must not be made when it is off")
	}
	if fmt.Sprint(f.batches) != "[2]" {
		t.Errorf("OCR batches = %v, want only the pages read for the suggestion", f.batches)
	}
	if got, _ := os.ReadFile(scan); !bytes.Equal(got, original) {
		t.Error("the inbox file must not change")
	}
}

func TestRefusedTextLayerStillQueuesTheDocument(t *testing.T) {
	f := &fakeOCR{layerStatus: http.StatusUnprocessableEntity}
	p, db, scan, original := textLayerSetup(t, f, 1, true)

	p.Process(context.Background(), alice, "scan.pdf")
	requireQueued(t, db)

	if !f.layerCalled {
		t.Fatal("the text layer should have been asked for")
	}
	if got, _ := os.ReadFile(scan); !bytes.Equal(got, original) {
		t.Error("the inbox file must stay as it was")
	}
}
