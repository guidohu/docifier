//go:build unix

package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenReportsUnwritableDatabase(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write everything")
	}

	t.Run("folder", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "test.db")
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0o755) })

		_, err := Open(path)
		var nw *NotWritableError
		if !errors.As(err, &nw) || !nw.IsDir || nw.Path != dir {
			t.Fatalf("want NotWritableError for folder %s, got %v", dir, err)
		}
		if !strings.Contains(err.Error(), "owned by uid") {
			t.Errorf("error does not name the owner: %v", err)
		}
	})

	t.Run("file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "test.db")
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		db.Close()
		if err := os.Chmod(path, 0o444); err != nil {
			t.Fatal(err)
		}

		_, err = Open(path)
		var nw *NotWritableError
		if !errors.As(err, &nw) || nw.IsDir || nw.Path != path {
			t.Fatalf("want NotWritableError for file %s, got %v", path, err)
		}
	})
}
