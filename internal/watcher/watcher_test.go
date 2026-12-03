package watcher

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/net/webdav"

	"docifier/internal/storage"
)

func localFS(t *testing.T, dir string) storage.FS {
	t.Helper()
	f, err := storage.NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestWaitUntilStableForAlreadyWrittenFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "scan.pdf"), []byte("%PDF-1.4 ..."), 0o644); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	if !waitUntilStable(context.Background(), localFS(t, dir), "scan.pdf") {
		t.Fatal("expected a file that never changes to be reported stable")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("took too long to detect stability: %v", elapsed)
	}
}

func TestWaitUntilStableMissingFile(t *testing.T) {
	if waitUntilStable(context.Background(), localFS(t, t.TempDir()), "does-not-exist.pdf") {
		t.Fatal("expected false for a file that never appears")
	}
}

func TestDispatchCallsHandleOnceForSamePath(t *testing.T) {
	dir := t.TempDir()
	path := "scan.pdf"
	if err := os.WriteFile(filepath.Join(dir, path), []byte("%PDF-1.4 ..."), 0o644); err != nil {
		t.Fatal(err)
	}

	w := &Watcher{f: localFS(t, dir), seen: map[string]time.Time{}}
	calls := make(chan string, 10)
	ctx := context.Background()

	w.dispatch(ctx, path, func(p string) { calls <- p })
	w.dispatch(ctx, path, func(p string) { calls <- p }) // duplicate event, should be a no-op

	select {
	case <-calls:
	case <-time.After(3 * time.Second):
		t.Fatal("expected handle to be called at least once")
	}

	select {
	case p := <-calls:
		t.Fatalf("handle called a second time for %s, want exactly once", p)
	case <-time.After(1 * time.Second):
		// expected: no second call
	}
}

func TestScanDispatchesNewFilesAndSkipsAlreadySeen(t *testing.T) {
	dir := t.TempDir()
	first := "a.pdf"
	if err := os.WriteFile(filepath.Join(dir, first), []byte("%PDF-1.4 ..."), 0o644); err != nil {
		t.Fatal(err)
	}

	w := &Watcher{f: localFS(t, dir), seen: map[string]time.Time{}}
	calls := make(chan string, 10)
	handle := func(p string) { calls <- p }
	ctx := context.Background()

	w.scan(ctx, handle)
	select {
	case p := <-calls:
		if p != first {
			t.Fatalf("got %s, want %s", p, first)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected the existing file to be dispatched")
	}

	// A second scan with nothing new must not re-dispatch the same file —
	// this is what keeps the periodic backstop scan from reprocessing
	// everything in the folder on every tick.
	w.scan(ctx, handle)
	select {
	case p := <-calls:
		t.Fatalf("unexpected re-dispatch of %s on an unchanged directory", p)
	case <-time.After(500 * time.Millisecond):
		// expected
	}

	// A genuinely new file must still be picked up by a later scan.
	second := "b.pdf"
	if err := os.WriteFile(filepath.Join(dir, second), []byte("%PDF-1.4 ..."), 0o644); err != nil {
		t.Fatal(err)
	}
	w.scan(ctx, handle)
	select {
	case p := <-calls:
		if p != second {
			t.Fatalf("got %s, want %s", p, second)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected the newly added file to be dispatched")
	}
}

// TestRunPicksUpFileAddedAfterStartupViaPeriodicScan is the backstop this
// whole mechanism exists for: a file written to the watched directory after
// Run has already started must still be processed even in the worst case
// where a live filesystem event is missed — Docker bind-mount/virtiofs
// bridges are known to drop inotify events in practice. We can't easily
// force fsnotify itself to miss an event in a test, so this exercises the
// real guarantee that matters: the file is picked up within one interval
// regardless of which path (live event or periodic scan) catches it.
func TestRunPicksUpFileAddedAfterStartupViaPeriodicScan(t *testing.T) {
	old := scanInterval
	scanInterval = 100 * time.Millisecond
	defer func() { scanInterval = old }()

	dir := t.TempDir()
	calls := make(chan string, 10)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Run(ctx, localFS(t, dir), func(p string) { calls <- p })

	time.Sleep(150 * time.Millisecond) // let Run register with fsnotify
	path := "late.pdf"
	if err := os.WriteFile(filepath.Join(dir, path), []byte("%PDF-1.4 ..."), 0o644); err != nil {
		t.Fatal(err)
	}

	select {
	case p := <-calls:
		if p != path {
			t.Fatalf("got %s, want %s", p, path)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("file added after startup was never picked up")
	}
}

func TestScanIgnoresFoldersHiddenAndNonPDFFiles(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "sub.pdf"), 0o755) // a folder that looks like a PDF
	os.WriteFile(filepath.Join(dir, ".hidden.pdf"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "ok.pdf"), []byte("x"), 0o644)

	w := &Watcher{f: localFS(t, dir), seen: map[string]time.Time{}}
	calls := make(chan string, 10)
	w.scan(context.Background(), func(p string) { calls <- p })

	select {
	case p := <-calls:
		if p != "ok.pdf" {
			t.Fatalf("got %s, want ok.pdf", p)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected ok.pdf")
	}
	select {
	case p := <-calls:
		t.Fatalf("unexpected dispatch of %s", p)
	case <-time.After(500 * time.Millisecond):
	}
}

// An ownCloud upload folder has no filesystem events: new files are found by
// listing it.
func TestRunPollsAnOwnCloudFolder(t *testing.T) {
	oldScan, oldStable := remoteScanInterval, remoteStableInterval
	remoteScanInterval, remoteStableInterval = 100*time.Millisecond, 50*time.Millisecond
	defer func() { remoteScanInterval, remoteStableInterval = oldScan, oldStable }()

	dir := t.TempDir()
	h := &webdav.Handler{Prefix: "/dav", FileSystem: webdav.Dir(dir), LockSystem: webdav.NewMemLS()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "alice" || p != "pw" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()

	f, err := storage.NewDAV(storage.Conn{URL: srv.URL + "/dav/", Username: "alice", Password: "pw"}, "")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "early.pdf"), []byte("%PDF-1.4"), 0o644)

	calls := make(chan string, 10)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Run(ctx, f, func(p string) { calls <- p })

	expect := func(want string) {
		t.Helper()
		select {
		case p := <-calls:
			if p != want {
				t.Fatalf("got %s, want %s", p, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s was never picked up", want)
		}
	}
	expect("early.pdf")

	os.WriteFile(filepath.Join(dir, "late.pdf"), []byte("%PDF-1.4"), 0o644)
	expect("late.pdf")

	// Handled once only, although every poll lists it again.
	select {
	case p := <-calls:
		t.Fatalf("%s handled twice", p)
	case <-time.After(600 * time.Millisecond):
	}
}

// A file that left the folder (filed, deleted) is forgotten, so a new file of
// the same name later — the same document dropped in again — is handled too.
func TestScanHandlesAFileAgainAfterItLeftTheFolder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "scan.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.4 ..."), 0o644); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{f: localFS(t, dir), seen: map[string]time.Time{}}
	calls := make(chan string, 10)
	handle := func(p string) { calls <- p }
	ctx := context.Background()

	wantCall := func(what string) {
		t.Helper()
		select {
		case <-calls:
		case <-time.After(3 * time.Second):
			t.Fatalf("expected %s to be dispatched", what)
		}
	}

	w.scan(ctx, handle)
	wantCall("the first file")

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	w.scan(ctx, handle) // notices it is gone
	if err := os.WriteFile(path, []byte("%PDF-1.4 again"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.scan(ctx, handle)
	wantCall("the file of the same name")
}
