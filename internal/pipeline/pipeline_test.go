package pipeline

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"docifier/internal/app"
	"docifier/internal/config"
	"docifier/internal/secret"
	"docifier/internal/store"
	"docifier/internal/timing"
)

const alice = "alice"

// A one-page PDF with no text layer, so the page goes to OCR.
const scannedPDF = `%PDF-1.4
1 0 obj
<< /Type /Catalog /Pages 2 0 R >>
endobj
2 0 obj
<< /Type /Pages /Kids [3 0 R] /Count 1 >>
endobj
3 0 obj
<< /Type /Page /Parent 2 0 R /Resources << >> /MediaBox [0 0 200 200] /Contents 5 0 R >>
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

func TestProcessRecordsHowLongEachStepTook(t *testing.T) {
	ocrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"texts":["Invoice from ACME, 3 March 2026"]}`))
	}))
	defer ocrSrv.Close()
	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/embeddings":
			w.Write([]byte(`{"embedding":[0.1,0.2,0.3]}`))
		case "/api/chat":
			// Both model calls get an answer that parses for either.
			w.Write([]byte(`{"message":{"content":"{\"suggested_dir\":\"Invoices\",\"suggested_filename\":\"acme.pdf\",\"name\":\"acme\",\"summary\":\"An invoice\"}"},"done":true}` + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ollamaSrv.Close()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	box, err := secret.FromPassphrase("test")
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(db, app.Options{
		Models: app.Models{OllamaHost: ollamaSrv.URL, OCRHost: ocrSrv.URL, VisionModel: "v", EmbedModel: "e"},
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
	if err := os.WriteFile(filepath.Join(upload, "scan.pdf"), []byte(scannedPDF), 0o644); err != nil {
		t.Fatal(err)
	}

	p := &Pipeline{App: a, Cfg: &config.Config{MaxPagesForVision: 3, RenderDPI: 50, TopKNeighbors: 5, TopKCorrections: 3, MaxDirCandidates: 3}}
	p.Process(context.Background(), alice, "scan.pdf")

	if item, err := db.PendingByStatus(alice, "pending"); err != nil || len(item) != 1 {
		errs, _ := db.PendingByStatus(alice, "error")
		t.Fatalf("expected the document in the review queue, got %v (%v); errors: %+v", item, err, errs)
	}
	stats, err := db.ProcessingInDir(alice, store.StatsReview, "")
	if err != nil {
		t.Fatal(err)
	}
	st, ok := stats["scan.pdf"]
	if !ok || st.Pages != 1 || st.OCRPages != 1 {
		t.Fatalf("statistics: %+v", stats)
	}
	var names []string
	for _, s := range st.Steps {
		names = append(names, s.Name)
	}
	want := []string{timing.Fetch, timing.Render, timing.OCR, timing.Embed, timing.Retrieve, timing.Analyze, timing.Suggest, timing.Save}
	if got := strings.Join(names, ","); got != strings.Join(want, ",") {
		t.Errorf("steps = %s, want %s", got, strings.Join(want, ","))
	}
}
