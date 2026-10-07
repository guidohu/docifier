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

	text, images, err := ExtractText(context.Background(), ocr.New(ocrSrv.URL), path, 0, 100)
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
		ocrCalled = true
		w.Write([]byte(`{"text":"OCR recognized this"}`))
	}))
	defer ocrSrv.Close()

	text, _, err := ExtractText(context.Background(), ocr.New(ocrSrv.URL), path, 0, 100)
	if err != nil {
		t.Fatalf("ExtractText: %v", err)
	}
	if !ocrCalled {
		t.Error("expected OCR sidecar to be called when the page has no real embedded text layer")
	}
	if text != "OCR recognized this" {
		t.Errorf("expected text from OCR, got %q", text)
	}
}

func TestGuessDocDatePrefersISOFormat(t *testing.T) {
	text := "Rechnung vom 15.10.2013\nReferenz 2013-10-20 abc"
	if got := GuessDocDate(text); got != "2013-10-20" {
		t.Errorf("expected the ISO-style date to win, got %q", got)
	}
}

func TestGuessDocDateFallsBackToGermanFormat(t *testing.T) {
	text := "Datum: 15.10.2013\nBetrag: 42.00 EUR"
	if got := GuessDocDate(text); got != "2013-10-15" {
		t.Errorf("expected the German-style date converted to ISO, got %q", got)
	}
}

func TestGuessDocDateReturnsEmptyWhenNoDateFound(t *testing.T) {
	if got := GuessDocDate("no dates here at all"); got != "" {
		t.Errorf("expected no date, got %q", got)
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
