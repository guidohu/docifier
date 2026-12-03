package pdfdoc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
