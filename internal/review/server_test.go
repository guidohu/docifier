package review

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"docifier/internal/storage"
)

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
	if err := os.WriteFile(filepath.Join(dir, ".hidden"), []byte("99999"), 0o644); err != nil {
		t.Fatal(err)
	}

	f, err := storage.NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	count, size, indexed := dirStats(context.Background(), f, "", map[string]string{"sub/b.pdf": "content", "gone.pdf": "path"})
	if count != 2 {
		t.Errorf("got count %d want 2", count)
	}
	if size != 7 {
		t.Errorf("got size %d want 7", size)
	}
	if indexed != 1 {
		t.Errorf("got %d indexed, want 1", indexed)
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
