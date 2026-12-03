package pdfdoc

import (
	"bytes"
	"errors"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// minimalPDF is a tiny, hand-built single-page PDF with the text "Hello
// Docifier" on it, used to smoke-test the go-fitz integration without any
// external fixture files.
const minimalPDF = `%PDF-1.4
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
<< /Length 58 >>
stream
BT /F1 18 Tf 20 100 Td (Hello Docifier) Tj ET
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

func writeMinimalPDF(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.pdf")
	if err := os.WriteFile(path, []byte(minimalPDF), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExtractRendersPageAndText(t *testing.T) {
	path := writeMinimalPDF(t)

	pages, err := Extract(path, 100, 0)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(pages) != 1 {
		t.Fatalf("expected 1 page, got %d", len(pages))
	}

	if !strings.Contains(pages[0].Text, "Hello Docifier") {
		t.Errorf("expected embedded text layer to contain %q, got %q", "Hello Docifier", pages[0].Text)
	}

	img, err := png.Decode(bytes.NewReader(pages[0].PNG))
	if err != nil {
		t.Fatalf("decode rendered PNG: %v", err)
	}
	b := img.Bounds()
	if b.Dx() == 0 || b.Dy() == 0 {
		t.Errorf("rendered image has zero size: %v", b)
	}
}

func TestExtractRespectsMaxPages(t *testing.T) {
	path := writeMinimalPDF(t)

	pages, err := Extract(path, 72, 1)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(pages) != 1 {
		t.Fatalf("expected maxPages=1 to cap at 1 page, got %d", len(pages))
	}
}

func TestPageCount(t *testing.T) {
	path := writeMinimalPDF(t)
	n, err := PageCount(path)
	if err != nil {
		t.Fatalf("PageCount: %v", err)
	}
	if n != 1 {
		t.Errorf("expected 1 page, got %d", n)
	}
}

func TestRenderJPEG(t *testing.T) {
	path := writeMinimalPDF(t)

	data, err := RenderJPEG(path, 0, 72, 80)
	if err != nil {
		t.Fatalf("RenderJPEG: %v", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode rendered JPEG: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 200 || b.Dy() != 200 {
		t.Errorf("rendered size = %v, want 200x200 at 72 DPI", b)
	}

	for _, page := range []int{-1, 1} {
		if _, err := RenderJPEG(path, page, 72, 80); !errors.Is(err, ErrNoSuchPage) {
			t.Errorf("page %d: err = %v, want ErrNoSuchPage", page, err)
		}
	}
}
