package extract

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"docifier/internal/ocr"
	"docifier/internal/timing"
)

// pdfWithEmbeddedText has a real, substantial text layer — the
// "born-digital PDF" case, where OCR should be skipped entirely.
const pdfWithEmbeddedText = `%PDF-1.4
1 0 obj
<< /Type /Catalog /Pages 2 0 R >>
endobj
2 0 obj
<< /Type /Pages /Kids [3 0 R] /Count 1 >>
endobj
3 0 obj
<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 4 0 R >> >> /MediaBox [0 0 200 200] /Contents 5 0 R >>
endobj
4 0 obj
<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>
endobj
5 0 obj
<< /Length 73 >>
stream
BT /F1 18 Tf 20 100 Td (This is a real embedded text layer) Tj ET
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

// pdfWithoutEmbeddedText has an empty content stream — standing in for a
// pure scan, where the page carries only a raster image and no text layer
// at all, so OCR is the only source of text.
const pdfWithoutEmbeddedText = `%PDF-1.4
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

func writePDF(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.pdf")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExtractTextTrustsSubstantialEmbeddedTextLayer(t *testing.T) {
	path := writePDF(t, pdfWithEmbeddedText)

	ocrCalled := false
	ocrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ocrCalled = true
		w.Write([]byte(`{"text":"should not be used"}`))
	}))
	defer ocrSrv.Close()

	text, images, err := ExtractText(context.Background(), ocr.New(ocrSrv.URL), path, 0, 100, nil)
	if err != nil {
		t.Fatalf("ExtractText: %v", err)
	}
	if ocrCalled {
		t.Error("expected OCR sidecar not to be called when the embedded text layer is substantial")
	}
	if !strings.Contains(text, "real embedded text layer") {
		t.Errorf("expected text to come from the PDF's embedded layer, got %q", text)
	}
	if len(images) != 1 {
		t.Errorf("expected one rendered page image, got %d", len(images))
	}
}

func TestExtractTextFallsBackToOCRWhenEmbeddedTextIsSparse(t *testing.T) {
	path := writePDF(t, pdfWithoutEmbeddedText)

	ocrCalled := false
	ocrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ocr/batch" {
			t.Errorf("expected pages to be sent to /ocr/batch, got %s", r.URL.Path)
		}
		ocrCalled = true
		w.Write([]byte(`{"texts":["OCR recognized this"]}`))
	}))
	defer ocrSrv.Close()

	rec := timing.New()
	text, _, err := ExtractText(context.Background(), ocr.New(ocrSrv.URL), path, 0, 100, rec)
	if err != nil {
		t.Fatalf("ExtractText: %v", err)
	}
	if rec.Pages != 1 || rec.OCRPages != 1 {
		t.Errorf("pages %d, OCR pages %d; want 1 and 1", rec.Pages, rec.OCRPages)
	}
	if steps := rec.Steps(); len(steps) != 2 || steps[0].Name != timing.Render || steps[1].Name != timing.OCR {
		t.Errorf("steps = %v, want render then ocr", steps)
	}
	if !ocrCalled {
		t.Error("expected OCR sidecar to be called when the page has no real embedded text layer")
	}
	if text != "OCR recognized this" {
		t.Errorf("expected text from OCR, got %q", text)
	}
}

func TestPreviewReturnsShortTextUnchanged(t *testing.T) {
	if got := Preview("  hello   world  ", 100); got != "hello world" {
		t.Errorf("expected collapsed whitespace, got %q", got)
	}
}

func TestPreviewTruncatesLongText(t *testing.T) {
	got := Preview(strings.Repeat("word ", 100), 20)
	if n := len([]rune(got)); n > 21 { // 20 chars + the ellipsis rune
		t.Errorf("expected preview capped near 20 runes, got %d: %q", n, got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("expected truncated preview to end with an ellipsis, got %q", got)
	}
}
