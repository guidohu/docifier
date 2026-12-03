package pdfdoc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gen2brain/go-fitz"

	"docifier/internal/pdfdoc/pdftest"
)

func writePDF(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "doc.pdf")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// pageTexts reads back the text of each page, to see which pages a PDF has.
func pageTexts(t *testing.T, data []byte) []string {
	t.Helper()
	texts, err := Texts(writePDF(t, data), 0)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	for i := range texts {
		texts[i] = strings.Fields(texts[i] + " -")[0]
	}
	return texts
}

func TestRemovePagesKeepsTheOthersInOrder(t *testing.T) {
	ctx := context.Background()
	data := pdftest.Build("one", "two", "three", "four")

	out, err := RemovePages(ctx, data, []int{2, 4, 2})
	if err != nil {
		t.Fatalf("RemovePages: %v", err)
	}
	if got := pageTexts(t, out); strings.Join(got, ",") != "one,three" {
		t.Errorf("pages left = %v, want [one three]", got)
	}

	if _, err := RemovePages(ctx, data, []int{1, 2, 3, 4}); !errors.Is(err, ErrNoPagesLeft) {
		t.Errorf("removing every page: err = %v, want ErrNoPagesLeft", err)
	}
	for _, p := range []int{0, 5} {
		if _, err := RemovePages(ctx, data, []int{p}); !errors.Is(err, ErrNoSuchPage) {
			t.Errorf("page %d: err = %v, want ErrNoSuchPage", p, err)
		}
	}
}

// landscape reports, per page, whether MuPDF shows it wider than tall
// (rotation applied): the test PDFs are A4 portrait, so a page turned a
// quarter turn is landscape.
func landscape(t *testing.T, data []byte) []bool {
	t.Helper()
	doc, err := fitz.New(writePDF(t, data))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer doc.Close()
	out := make([]bool, doc.NumPage())
	for i := range out {
		b, err := doc.Bound(i)
		if err != nil {
			t.Fatalf("bounds of page %d: %v", i+1, err)
		}
		out[i] = b.Dx() > b.Dy()
	}
	return out
}

func TestRotatePagesTurnsOnlyThoseAndAddsUp(t *testing.T) {
	ctx := context.Background()
	data := pdftest.Build("one", "two", "three")

	out, err := RotatePages(ctx, data, []int{2, 3, 2}, 90)
	if err != nil {
		t.Fatalf("RotatePages: %v", err)
	}
	if got := fmt.Sprint(landscape(t, out)); got != "[false true true]" {
		t.Errorf("landscape = %s, want [false true true]", got)
	}
	// The pages, and their text, stay as they were.
	if got := pageTexts(t, out); strings.Join(got, ",") != "one,two,three" {
		t.Errorf("pages = %v, want [one two three]", got)
	}

	// Turning back the other way, and on past the start, adds up.
	back, err := RotatePages(ctx, out, []int{2, 3}, -90)
	if err != nil {
		t.Fatalf("rotate back: %v", err)
	}
	if got := fmt.Sprint(landscape(t, back)); got != "[false false false]" {
		t.Errorf("after turning back, landscape = %s, want all portrait", got)
	}
	ccw, err := RotatePages(ctx, back, []int{1}, -90)
	if err != nil {
		t.Fatalf("rotate counterclockwise: %v", err)
	}
	if got := fmt.Sprint(landscape(t, ccw)); got != "[true false false]" {
		t.Errorf("counterclockwise from upright: landscape = %s, want [true false false]", got)
	}

	for _, deg := range []int{0, 45, 360, -720} {
		if _, err := RotatePages(ctx, data, []int{1}, deg); !errors.Is(err, ErrBadRotation) {
			t.Errorf("%d degrees: err = %v, want ErrBadRotation", deg, err)
		}
	}
	for _, p := range []int{0, 4} {
		if _, err := RotatePages(ctx, data, []int{p}, 90); !errors.Is(err, ErrNoSuchPage) {
			t.Errorf("page %d: err = %v, want ErrNoSuchPage", p, err)
		}
	}
}

func TestMergeJoinsPagesInOrder(t *testing.T) {
	ctx := context.Background()
	out, err := Merge(ctx, [][]byte{pdftest.Build("b1", "b2"), pdftest.Build("a1"), pdftest.Build("c1")})
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if got := pageTexts(t, out); strings.Join(got, ",") != "b1,b2,a1,c1" {
		t.Errorf("pages = %v, want [b1 b2 a1 c1]", got)
	}
	if _, err := Merge(ctx, [][]byte{pdftest.Build("x")}); err == nil {
		t.Error("merging a single document should fail")
	}
}

func TestSplitCutsBeforeThePageGiven(t *testing.T) {
	ctx := context.Background()
	data := pdftest.Build("one", "two", "three", "four")
	for at, want := range map[int][2]string{
		2: {"one", "two,three,four"},
		3: {"one,two", "three,four"},
		4: {"one,two,three", "four"},
	} {
		first, second, err := Split(ctx, data, at)
		if err != nil {
			t.Fatalf("Split at %d: %v", at, err)
		}
		if got := strings.Join(pageTexts(t, first), ","); got != want[0] {
			t.Errorf("split at %d: first part = %s, want %s", at, got, want[0])
		}
		if got := strings.Join(pageTexts(t, second), ","); got != want[1] {
			t.Errorf("split at %d: second part = %s, want %s", at, got, want[1])
		}
	}
	for _, at := range []int{-1, 0, 1, 5} {
		if _, _, err := Split(ctx, data, at); !errors.Is(err, ErrBadSplit) {
			t.Errorf("split at %d: err = %v, want ErrBadSplit", at, err)
		}
	}
	if _, _, err := Split(ctx, pdftest.Build("only"), 2); !errors.Is(err, ErrBadSplit) {
		t.Errorf("splitting a single page: err = %v, want ErrBadSplit", err)
	}
}

func TestPagesFlagsBlankPages(t *testing.T) {
	pages, err := Pages(writePDF(t, pdftest.Build("Invoice", "", "Terms")))
	if err != nil {
		t.Fatalf("Pages: %v", err)
	}
	var blank []bool
	for _, p := range pages {
		blank = append(blank, p.Blank)
	}
	if len(blank) != 3 || blank[0] || !blank[1] || blank[2] {
		t.Errorf("blank = %v, want [false true false]", blank)
	}
}
