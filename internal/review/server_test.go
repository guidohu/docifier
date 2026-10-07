package review

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSafeJoinAllowsWithinRoot(t *testing.T) {
	got, err := safeJoin("/archive", "Finance/Invoices", "2026-01-01_Acme.pdf")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := filepath.Join("/archive", "Finance/Invoices", "2026-01-01_Acme.pdf")
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestSafeJoinRejectsTraversal(t *testing.T) {
	cases := []struct {
		dir, filename string
	}{
		{"../../etc", "passwd"},
		{"Finance", "../../../etc/passwd"},
		{"..", "foo.pdf"},
	}
	for _, c := range cases {
		if _, err := safeJoin("/archive", c.dir, c.filename); err == nil {
			t.Errorf("expected error for dir=%q filename=%q, got none", c.dir, c.filename)
		}
	}
}

func TestMoveFileSameFilesystem(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.pdf")
	dst := filepath.Join(dir, "sub", "dst.pdf")

	if err := os.WriteFile(src, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := moveFile(src, dst); err != nil {
		t.Fatalf("moveFile: %v", err)
	}

	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Errorf("expected source to be gone, stat err = %v", err)
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read dest: %v", err)
	}
	if string(data) != "content" {
		t.Errorf("got content %q", data)
	}
}

func TestCleanRelPath(t *testing.T) {
	cases := map[string]string{
		"":              "",
		"/":             "",
		"Finance":       "Finance",
		"/Finance":      "Finance",
		"Finance/2026":  "Finance/2026",
		"../../etc":     "etc",
		"Finance/../..": "",
	}
	for in, want := range cases {
		if got := cleanRelPath(in); got != want {
			t.Errorf("cleanRelPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDirStats(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.pdf"), []byte("1234"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "b.pdf"), []byte("123"), 0o644); err != nil {
		t.Fatal(err)
	}

	count, size, err := dirStats(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 2 {
		t.Errorf("got count %d want 2", count)
	}
	if size != 7 {
		t.Errorf("got size %d want 7", size)
	}
}

func TestParseID(t *testing.T) {
	id, err := parseID("42")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != 42 {
		t.Errorf("got %d want 42", id)
	}

	if _, err := parseID("not-a-number"); err == nil {
		t.Error("expected error for non-numeric id")
	}
}
