package watcher

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIsPDF(t *testing.T) {
	cases := map[string]bool{
		"scan.pdf":  true,
		"scan.PDF":  true,
		"scan.PdF":  true,
		"scan.txt":  false,
		".scan.pdf": false, // hidden/incomplete-transfer marker files
		"noext":     false,
		"a/b/c.pdf": true,
	}
	for name, want := range cases {
		if got := isPDF(name); got != want {
			t.Errorf("isPDF(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestWaitUntilStableForAlreadyWrittenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scan.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.4 ..."), 0o644); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	if !waitUntilStable(path) {
		t.Fatal("expected a file that never changes to be reported stable")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("took too long to detect stability: %v", elapsed)
	}
}

func TestWaitUntilStableMissingFile(t *testing.T) {
	if waitUntilStable(filepath.Join(t.TempDir(), "does-not-exist.pdf")) {
		t.Fatal("expected false for a file that never appears")
	}
}

func TestDispatchCallsHandleOnceForSamePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scan.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.4 ..."), 0o644); err != nil {
		t.Fatal(err)
	}

	w := &Watcher{seen: map[string]bool{}}
	calls := make(chan string, 10)

	w.dispatch(path, func(p string) { calls <- p })
	w.dispatch(path, func(p string) { calls <- p }) // duplicate event, should be a no-op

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
	first := filepath.Join(dir, "a.pdf")
	if err := os.WriteFile(first, []byte("%PDF-1.4 ..."), 0o644); err != nil {
		t.Fatal(err)
	}

	w := &Watcher{seen: map[string]bool{}}
	calls := make(chan string, 10)
	handle := func(p string) { calls <- p }

	w.scan(dir, handle)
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
	w.scan(dir, handle)
	select {
	case p := <-calls:
		t.Fatalf("unexpected re-dispatch of %s on an unchanged directory", p)
	case <-time.After(500 * time.Millisecond):
		// expected
	}

	// A genuinely new file must still be picked up by a later scan.
	second := filepath.Join(dir, "b.pdf")
	if err := os.WriteFile(second, []byte("%PDF-1.4 ..."), 0o644); err != nil {
		t.Fatal(err)
	}
	w.scan(dir, handle)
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
	go Run(ctx, dir, func(p string) { calls <- p })

	time.Sleep(150 * time.Millisecond) // let Run register with fsnotify
	path := filepath.Join(dir, "late.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.4 ..."), 0o644); err != nil {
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
