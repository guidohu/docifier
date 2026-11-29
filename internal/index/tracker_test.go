package index

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"docifier/internal/ocr"
	"docifier/internal/ollama"
	"docifier/internal/store"
	"docifier/internal/timing"
)

func openTestDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestStartGuardsAgainstConcurrentRuns(t *testing.T) {
	tr := &Tracker{}
	tr.mu.Lock()
	tr.status.Running = true
	tr.mu.Unlock()

	if started := tr.Start(nil, alice, nil, nil, "", 0, 0, nil); started {
		t.Fatal("expected Start to refuse a second concurrent run")
	}
}

func TestStartOnEmptyArchiveFinishesCleanly(t *testing.T) {
	db := openTestDB(t)
	// No archive files means Sync never needs to call Ollama or OCR, so
	// unreachable clients are fine here.
	client := ollama.New("http://127.0.0.1:1")
	ocrClient := ocr.New("http://127.0.0.1:1")
	archiveRoot := t.TempDir()

	tr := &Tracker{}
	if started := tr.Start(db, alice, client, ocrClient, "embed-model", 3, 150, localFS(t, archiveRoot)); !started {
		t.Fatal("expected Start to begin a run")
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !tr.Snapshot().Running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	st := tr.Snapshot()
	if st.Running {
		t.Fatal("expected run to finish within 5s")
	}
	if !st.HasRunOnce {
		t.Error("expected HasRunOnce to be true after a completed run")
	}
	if st.LastErr != "" {
		t.Errorf("expected no error for an empty archive, got %q", st.LastErr)
	}
	if st.LastAdded != 0 {
		t.Errorf("expected 0 added for an empty archive, got %d", st.LastAdded)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// plainFiles puts files into dir that are not PDFs, so they are indexed by
// their path and name alone (no OCR needed).
func plainFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		writePDF(t, dir, n, "not a pdf")
	}
}

func TestScanCountsWhatIsIndexed(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	plainFiles(t, root, "a.txt", "b.txt", "c.txt")
	db.InsertCatalogEntry(alice, store.CatalogEntry{Path: "a.txt", Dir: ".", Filename: "a.txt", EmbeddingSource: "content"})
	db.InsertCatalogEntry(alice, store.CatalogEntry{Path: "b.txt", Dir: ".", Filename: "b.txt", EmbeddingSource: "path"})
	// A file that has since been deleted from the archive is not counted.
	db.InsertCatalogEntry(alice, store.CatalogEntry{Path: "gone.txt", Dir: ".", Filename: "gone.txt", EmbeddingSource: "content"})

	tr := &Tracker{}
	if c, _ := tr.Coverage(db, alice); c.Scanned {
		t.Error("nothing has listed the archive yet")
	}
	if !tr.Scan(localFS(t, root)) {
		t.Fatal("expected the scan to start")
	}
	waitFor(t, "the scan", func() bool { return !tr.Snapshot().Scanning })

	c, err := tr.Coverage(db, alice)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Scanned || c.Total != 3 || c.Indexed != 2 || c.NameOnly != 1 {
		t.Errorf("coverage = %+v", c)
	}
	if got, _ := db.CatalogCount(alice); got != 3 {
		t.Errorf("a scan must not touch the catalog, has %d entries", got)
	}
}

func TestMissingOnlyIndexesWhatIsNotThereAndFullRedoesEverything(t *testing.T) {
	embedSrv := embeddingServer(t)
	defer embedSrv.Close()
	db := openTestDB(t)
	root := t.TempDir()
	plainFiles(t, root, "a.txt", "b.txt")
	db.InsertCatalogEntry(alice, store.CatalogEntry{Path: "a.txt", Dir: ".", Filename: "a.txt", EmbeddingSource: "content", ContentText: "old"})
	db.InsertCatalogEntry(alice, store.CatalogEntry{Path: "gone.txt", Dir: ".", Filename: "gone.txt", EmbeddingSource: "content"})
	client, ocrClient := ollama.New(embedSrv.URL), ocr.New("http://127.0.0.1:1")
	run := func(mode Mode) Result {
		t.Helper()
		res, err := Run(context.Background(), db, alice, client, ocrClient, "m", 0, 100, localFS(t, root), Hooks{Mode: mode})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	if res := run(Missing); res.Added != 1 || res.Indexed != 1 {
		t.Errorf("missing: %+v, want only b.txt", res)
	}
	if got, _ := db.CatalogCount(alice); got != 3 {
		t.Errorf("missing must not drop anything, has %d entries", got)
	}

	// A full run reads both files again (a.txt had text before, but a text
	// file yields none now) and forgets the file that is gone.
	if res := run(Full); res.Added != 0 || res.Indexed != 2 {
		t.Errorf("full: %+v, want both files redone", res)
	}
	src, err := db.CatalogSources(alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(src) != 2 || src["a.txt"] != "path" || src["gone.txt"] != "" {
		t.Errorf("after full: %v", src)
	}
}

func TestPauseHoldsTheRunUntilResumed(t *testing.T) {
	var requests atomic.Int32
	var once sync.Once
	first, release := make(chan struct{}), make(chan struct{})
	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		once.Do(func() {
			close(first)
			<-release
		})
		w.Write([]byte(`{"embedding":[0.1,0.2,0.3]}`))
	}))
	defer embedSrv.Close()
	db := openTestDB(t)
	root := t.TempDir()
	plainFiles(t, root, "a.txt", "b.txt", "c.txt")

	tr := &Tracker{}
	if !tr.StartMode(Missing, db, alice, ollama.New(embedSrv.URL), ocr.New("http://127.0.0.1:1"), "m", 0, 100, localFS(t, root)) {
		t.Fatal("expected the run to start")
	}
	<-first
	if !tr.Pause() {
		t.Fatal("expected a run to pause")
	}
	if st := tr.Snapshot(); !st.Paused || !st.Pausing {
		t.Errorf("the first document is still being read: %+v", st)
	}
	close(release)
	waitFor(t, "the run to hold", func() bool { return !tr.Snapshot().Pausing })
	time.Sleep(50 * time.Millisecond)
	if st := tr.Snapshot(); !st.Running || !st.Paused || requests.Load() != 1 {
		t.Errorf("want a paused run after one document, got %+v after %d requests", st, requests.Load())
	}
	if tr.StartMode(Full, db, alice, nil, nil, "", 0, 0, nil) {
		t.Error("a paused run is still a run: no second one may start")
	}

	tr.Resume()
	waitFor(t, "the run to finish", func() bool { return !tr.Snapshot().Running })
	if st := tr.Snapshot(); st.LastAdded != 3 || st.LastStop || st.Paused {
		t.Errorf("after resume: %+v", st)
	}
}

func TestStopEndsAPausedRunAndKeepsWhatWasIndexed(t *testing.T) {
	var once sync.Once
	first, release := make(chan struct{}), make(chan struct{})
	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			close(first)
			<-release
		})
		w.Write([]byte(`{"embedding":[0.1,0.2,0.3]}`))
	}))
	defer embedSrv.Close()
	db := openTestDB(t)
	root := t.TempDir()
	plainFiles(t, root, "a.txt", "b.txt")

	tr := &Tracker{}
	tr.Start(db, alice, ollama.New(embedSrv.URL), ocr.New("http://127.0.0.1:1"), "m", 0, 100, localFS(t, root))
	<-first
	cur := tr.Snapshot().Current
	if cur != "a.txt" && cur != "b.txt" {
		t.Errorf("current file = %q, want one of the archive's files", cur)
	}
	// Its steps so far: fetched, no text to read (not a PDF), being embedded.
	if f := tr.Snapshot().File; f == nil || f.Path != cur || f.Running != timing.Embed || f.Done ||
		len(f.Steps) < 2 || f.Steps[0].Name != timing.Fetch || f.Note == "" {
		t.Errorf("file while embedding = %+v", f)
	}
	tr.Pause()
	close(release)
	waitFor(t, "the run to hold", func() bool { return !tr.Snapshot().Pausing })
	// Held between two files: none is being read, the one just done is shown.
	if st := tr.Snapshot(); st.Current != "" || st.File == nil || st.File.Path != cur || !st.File.Done || st.File.Running != "" {
		t.Errorf("while paused: current %q, file %+v", st.Current, st.File)
	}

	tr.Stop()
	st := tr.Snapshot()
	if st.Current != "" || st.File != nil {
		t.Errorf("a stopped run still has a current file: %q, %+v", st.Current, st.File)
	}
	if st.Running || !st.LastStop || st.LastErr != "" {
		t.Errorf("after stop: %+v", st)
	}
	if n, _ := db.CatalogCount(alice); n != 1 {
		t.Errorf("the document read before the pause stays indexed, catalog has %d", n)
	}
	// And a new run can start right away.
	if !tr.Start(db, alice, ollama.New(embedSrv.URL), ocr.New("http://127.0.0.1:1"), "m", 0, 100, localFS(t, root)) {
		t.Error("expected a new run to start after stop")
	}
	waitFor(t, "the new run", func() bool { return !tr.Snapshot().Running })
	if n, _ := db.CatalogCount(alice); n != 2 {
		t.Errorf("catalog has %d entries", n)
	}
}

func TestStartModePausedListsTheArchiveThenWaits(t *testing.T) {
	var requests atomic.Int32
	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Write([]byte(`{"embedding":[0.1,0.2,0.3]}`))
	}))
	defer embedSrv.Close()
	db := openTestDB(t)
	root := t.TempDir()
	plainFiles(t, root, "a.txt", "b.txt")

	var completed atomic.Int32
	tr := &Tracker{Completed: func() { completed.Add(1) }}
	if !tr.StartModePaused(Missing, db, alice, ollama.New(embedSrv.URL), ocr.New("http://127.0.0.1:1"), "m", 0, 100, localFS(t, root)) {
		t.Fatal("expected the run to start")
	}
	if st := tr.Snapshot(); !st.Running || !st.Paused {
		t.Errorf("want a paused run from the outset, got %+v", st)
	}
	waitFor(t, "the run to hold", func() bool { return !tr.Snapshot().Pausing })
	time.Sleep(50 * time.Millisecond)
	if paths, listed := tr.Listed(); !listed || len(paths) != 2 {
		t.Errorf("the archive is listed before the run holds: %v (listed %v)", paths, listed)
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("a paused run read %d documents", n)
	}

	tr.Resume()
	waitFor(t, "the run to finish", func() bool { return !tr.Snapshot().Running })
	if st := tr.Snapshot(); st.LastAdded != 2 || st.LastStop {
		t.Errorf("after resume: %+v", st)
	}
	if completed.Load() != 1 {
		t.Errorf("Completed called %d times", completed.Load())
	}
}

func TestCompletedIsNotCalledForAStoppedRun(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	plainFiles(t, root, "a.txt")
	var completed atomic.Int32
	tr := &Tracker{Completed: func() { completed.Add(1) }}
	tr.StartModePaused(Missing, db, alice, ollama.New("http://127.0.0.1:1"), ocr.New("http://127.0.0.1:1"), "m", 0, 100, localFS(t, root))
	tr.Stop()
	if st := tr.Snapshot(); !st.LastStop || completed.Load() != 0 {
		t.Errorf("after stop: %+v, Completed called %d times", st, completed.Load())
	}
}
