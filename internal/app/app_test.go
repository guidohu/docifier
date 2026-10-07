package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"docifier/internal/store"
)

func openTestDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestNewSeedsFromBootstrapOnFreshDB(t *testing.T) {
	db := openTestDB(t)
	archiveDir := t.TempDir()

	a, err := New(db, Bootstrap{
		ArchiveDir: archiveDir, OllamaHost: "http://localhost:11434",
		VisionModel: "vision-model", EmbedModel: "embed-model",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	got := a.Settings()
	if got.ArchiveDir != archiveDir || got.OllamaHost != "http://localhost:11434" {
		t.Errorf("unexpected seeded settings: %+v", got)
	}
	if got.Configured() {
		t.Error("expected not configured: UploadDir was never set")
	}

	// Seeding must have persisted, not just live in memory.
	persisted, err := db.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if persisted.ArchiveDir != archiveDir {
		t.Errorf("expected seed to persist to db, got %+v", persisted)
	}
}

func TestNewDoesNotOverrideExistingSettings(t *testing.T) {
	db := openTestDB(t)
	existingArchive := t.TempDir()
	if err := db.SaveSettings(store.Settings{
		ArchiveDir: existingArchive, UploadDir: t.TempDir(),
		OllamaHost: "http://existing:11434", VisionModel: "existing-vision", EmbedModel: "existing-embed",
	}); err != nil {
		t.Fatal(err)
	}

	a, err := New(db, Bootstrap{
		ArchiveDir: "/should/not/be/used", OllamaHost: "http://flag-default:11434",
		VisionModel: "flag-vision", EmbedModel: "flag-embed",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	got := a.Settings()
	if got.ArchiveDir != existingArchive || got.OllamaHost != "http://existing:11434" {
		t.Errorf("flags should not override persisted settings, got %+v", got)
	}
}

func TestUpdateRejectsMissingArchiveDir(t *testing.T) {
	db := openTestDB(t)
	a, err := New(db, Bootstrap{})
	if err != nil {
		t.Fatal(err)
	}

	err = a.Update(store.Settings{
		UploadDir: t.TempDir(), ArchiveDir: filepath.Join(t.TempDir(), "does-not-exist"),
	})
	if err == nil {
		t.Fatal("expected error for a non-existent archive dir")
	}

	// The rejected update must not have been persisted.
	persisted, _ := db.GetSettings()
	if persisted.ArchiveDir != "" {
		t.Errorf("expected rejected update to leave settings unchanged, got %+v", persisted)
	}
}

func TestUpdateCreatesUploadDirIfMissing(t *testing.T) {
	db := openTestDB(t)
	a, err := New(db, Bootstrap{})
	if err != nil {
		t.Fatal(err)
	}

	archiveDir := t.TempDir()
	uploadDir := filepath.Join(t.TempDir(), "new-upload-dir")

	if err := a.Update(store.Settings{UploadDir: uploadDir, ArchiveDir: archiveDir}); err != nil {
		t.Fatalf("Update: %v", err)
	}

	if info, err := os.Stat(uploadDir); err != nil || !info.IsDir() {
		t.Errorf("expected upload dir to be created: %v", err)
	}
}

func TestUpdatePersistsAndRebuildsClientOnHostChange(t *testing.T) {
	db := openTestDB(t)
	a, err := New(db, Bootstrap{OllamaHost: "http://original:11434"})
	if err != nil {
		t.Fatal(err)
	}
	if a.Client().BaseURL != "http://original:11434" {
		t.Fatalf("unexpected initial client host: %s", a.Client().BaseURL)
	}

	if err := a.Update(store.Settings{OllamaHost: "http://updated:11434"}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := a.Client().BaseURL; got != "http://updated:11434" {
		t.Errorf("expected client rebuilt with new host, got %s", got)
	}

	persisted, err := db.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if persisted.OllamaHost != "http://updated:11434" {
		t.Errorf("expected update to persist, got %+v", persisted)
	}
}

func TestUpdatePersistsAndRebuildsOCRClientOnHostChange(t *testing.T) {
	db := openTestDB(t)
	a, err := New(db, Bootstrap{OCRHost: "http://original:8000"})
	if err != nil {
		t.Fatal(err)
	}
	if a.OCRClient().BaseURL != "http://original:8000" {
		t.Fatalf("unexpected initial OCR client host: %s", a.OCRClient().BaseURL)
	}

	if err := a.Update(store.Settings{OCRHost: "http://updated:8000"}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := a.OCRClient().BaseURL; got != "http://updated:8000" {
		t.Errorf("expected OCR client rebuilt with new host, got %s", got)
	}

	persisted, err := db.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if persisted.OCRHost != "http://updated:8000" {
		t.Errorf("expected update to persist, got %+v", persisted)
	}
}

func TestWatcherRestartsOnUploadDirChange(t *testing.T) {
	db := openTestDB(t)
	a, err := New(db, Bootstrap{})
	if err != nil {
		t.Fatal(err)
	}

	type event struct{ path string }
	calls := make(chan event, 10)
	a.SetHandler(func(ctx context.Context, path string) { calls <- event{path} })

	dirA := t.TempDir()
	dirB := t.TempDir()

	if err := a.Update(store.Settings{UploadDir: dirA, ArchiveDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	a.Start()

	// Give the watcher goroutine a moment to register with fsnotify before
	// writing the file, same pattern as internal/watcher's own tests.
	time.Sleep(200 * time.Millisecond)
	pathA := filepath.Join(dirA, "a.pdf")
	if err := os.WriteFile(pathA, []byte("%PDF-1.4"), 0o644); err != nil {
		t.Fatal(err)
	}

	select {
	case ev := <-calls:
		if ev.path != pathA {
			t.Errorf("got %s, want %s", ev.path, pathA)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for watcher to pick up file in dirA")
	}

	// Switching the upload dir should stop watching dirA and start
	// watching dirB instead.
	if err := a.Update(store.Settings{UploadDir: dirB, ArchiveDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)

	// A file dropped in the old dir should no longer trigger anything.
	if err := os.WriteFile(filepath.Join(dirA, "ignored.pdf"), []byte("%PDF-1.4"), 0o644); err != nil {
		t.Fatal(err)
	}
	pathB := filepath.Join(dirB, "b.pdf")
	if err := os.WriteFile(pathB, []byte("%PDF-1.4"), 0o644); err != nil {
		t.Fatal(err)
	}

	select {
	case ev := <-calls:
		if ev.path != pathB {
			t.Fatalf("expected event for new dir (%s), got %s", pathB, ev.path)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for watcher to pick up file in dirB")
	}

	select {
	case ev := <-calls:
		t.Fatalf("unexpected extra event after switching dirs: %+v", ev)
	case <-time.After(1 * time.Second):
		// expected: no more events (old watcher no longer running)
	}
}
