package index

import (
	"context"
	"sync"
	"time"

	"docifier/internal/ocr"
	"docifier/internal/ollama"
	"docifier/internal/storage"
	"docifier/internal/store"
	"docifier/internal/timing"
)

// Status is a point-in-time snapshot of a Tracker's state, safe to read
// after the Tracker's mutex has been released.
type Status struct {
	Running bool
	Mode    Mode // of the current (or last) run
	// Paused is a pause that was asked for; Pausing says the current
	// document is still being finished, so the run has not stopped yet.
	Paused     bool
	Pausing    bool
	Done       int
	Total      int
	Current    string // the file being indexed right now
	LastAdded  int
	LastDone   int // documents read in the last run
	LastErr    string
	LastStop   bool // the last run was stopped before it finished
	StartedAt  time.Time
	FinishedAt time.Time
	HasRunOnce bool

	// File is the file being indexed right now, step by step, or between
	// two files (e.g. while paused) the one just finished; nil before the
	// run's first file and once the run is over.
	File *FileProgress

	Scanning  bool
	ScannedAt time.Time // when the archive was last listed (by a scan or a run)
	ScanErr   string
}

// FileProgress is where the indexing of one file is at.
type FileProgress struct {
	Path string
	timing.Live
}

// Coverage says how much of the archive is in the catalog, as of the last
// time the archive was listed.
type Coverage struct {
	Scanned  bool
	Total    int // files in the archive
	Indexed  int // of those, in the catalog
	NameOnly int // of those, indexed by path and name only (no text read)
}

// Tracker runs Sync in the background and exposes its progress, so the
// review UI can trigger a re-index and poll it without blocking on a single
// HTTP request (indexing a large archive can take a while). A run can be
// paused, resumed or stopped, and the archive can be listed on its own to
// see what is not indexed yet.
type Tracker struct {
	mu     sync.Mutex
	status Status

	paths   []string         // the archive as of the last listing
	file    *timing.Recorder // times the steps of status.File
	fileRel string
	listed  bool
	resume  chan struct{} // non-nil while paused; closed to resume
	cancel  context.CancelFunc
	stopped chan struct{} // closed when the current run is over

	// Completed, if set, is called after a run went through to the end
	// (not stopped, no error) — e.g. to forget a pause that was asked for
	// while its last document was read.
	Completed func()
}

func (t *Tracker) Snapshot() Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.status
	if t.file != nil {
		st.File = &FileProgress{Path: t.fileRel, Live: t.file.Live()}
	}
	return st
}

// Coverage compares the archive, as last listed, with the user's catalog.
func (t *Tracker) Coverage(db *store.DB, user string) (Coverage, error) {
	t.mu.Lock()
	paths, listed := t.paths, t.listed
	t.mu.Unlock()
	if !listed {
		return Coverage{}, nil
	}
	sources, err := db.CatalogSources(user)
	if err != nil {
		return Coverage{}, err
	}
	c := Coverage{Scanned: true, Total: len(paths)}
	for _, p := range paths {
		switch sources[p] {
		case "":
		case "path":
			c.Indexed++
			c.NameOnly++
		default:
			c.Indexed++
		}
	}
	return c, nil
}

// Listed returns the archive's files as of the last listing (by a scan or a
// run), and whether it has been listed yet. The slice must not be changed.
func (t *Tracker) Listed() ([]string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.paths, t.listed
}

func (t *Tracker) setPaths(paths []string) {
	t.mu.Lock()
	t.paths, t.listed = paths, true
	t.status.ScannedAt = time.Now()
	t.status.ScanErr = ""
	t.mu.Unlock()
}

// Start kicks off a run that indexes what is missing in a new goroutine
// unless one is already in progress, in which case it's a no-op. It returns
// true if a run was started.
func (t *Tracker) Start(db *store.DB, user string, client *ollama.Client, ocrClient *ocr.Client, embedModel string, maxPages int, dpi float64, archive storage.FS) bool {
	return t.StartMode(Missing, db, user, client, ocrClient, embedModel, maxPages, dpi, archive)
}

// StartMode is Start with the choice of what to index.
func (t *Tracker) StartMode(mode Mode, db *store.DB, user string, client *ollama.Client, ocrClient *ocr.Client, embedModel string, maxPages int, dpi float64, archive storage.FS) bool {
	return t.start(mode, false, db, user, client, ocrClient, embedModel, maxPages, dpi, archive)
}

// StartModePaused is StartMode for a run that is paused from the outset:
// it lists the archive, then waits before its first document until it is
// resumed (or stopped). It is how a pause outlives a restart.
func (t *Tracker) StartModePaused(mode Mode, db *store.DB, user string, client *ollama.Client, ocrClient *ocr.Client, embedModel string, maxPages int, dpi float64, archive storage.FS) bool {
	return t.start(mode, true, db, user, client, ocrClient, embedModel, maxPages, dpi, archive)
}

func (t *Tracker) start(mode Mode, paused bool, db *store.DB, user string, client *ollama.Client, ocrClient *ocr.Client, embedModel string, maxPages int, dpi float64, archive storage.FS) bool {
	t.mu.Lock()
	if t.status.Running {
		t.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	t.cancel, t.stopped = cancel, stopped
	t.resume = nil
	t.status.Running = true
	t.status.Mode = mode
	t.status.Paused, t.status.Pausing = false, false
	if paused {
		t.resume = make(chan struct{})
		t.status.Paused, t.status.Pausing = true, true
	}
	t.status.Done = 0
	t.status.Total = 0
	t.status.LastErr = ""
	t.status.LastStop = false
	t.status.StartedAt = time.Now()
	t.file, t.fileRel = nil, ""
	t.mu.Unlock()

	go func() {
		defer close(stopped)
		defer cancel()
		res, err := Run(ctx, db, user, client, ocrClient, embedModel, maxPages, dpi, archive, Hooks{
			Mode:   mode,
			Walked: t.setPaths,
			Progress: func(done, total int) {
				t.mu.Lock()
				t.status.Done = done
				t.status.Total = total
				t.mu.Unlock()
			},
			Started: func(rel string, rec *timing.Recorder) {
				t.mu.Lock()
				t.status.Current = rel
				t.file, t.fileRel = rec, rel
				t.mu.Unlock()
			},
			Finished: func(rel string, _ *timing.Recorder) {
				t.mu.Lock()
				if t.status.Current == rel {
					t.status.Current = ""
				}
				t.mu.Unlock()
			},
			Wait: t.waitIfPaused,
		})

		t.mu.Lock()
		t.status.Running = false
		t.status.Current = ""
		t.file, t.fileRel = nil, ""
		t.status.Paused, t.status.Pausing = false, false
		t.resume = nil
		t.status.HasRunOnce = true
		t.status.LastAdded = res.Added
		t.status.LastDone = res.Indexed
		t.status.FinishedAt = time.Now()
		completed := false
		if ctx.Err() != nil {
			t.status.LastStop = true
		} else if err != nil {
			t.status.LastErr = err.Error()
		} else {
			completed = true
		}
		done := t.Completed
		t.mu.Unlock()
		if completed && done != nil {
			done()
		}
	}()

	return true
}

// waitIfPaused blocks while the run is paused.
func (t *Tracker) waitIfPaused(ctx context.Context) error {
	for {
		t.mu.Lock()
		ch := t.resume
		if ch != nil {
			t.status.Pausing = false
		}
		t.mu.Unlock()
		if ch == nil {
			return nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Pause holds the running run before its next document (the one being read
// is finished first). It reports whether there was a run to pause.
func (t *Tracker) Pause() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.status.Running {
		return false
	}
	if t.resume == nil {
		t.resume = make(chan struct{})
		t.status.Paused, t.status.Pausing = true, true
	}
	return true
}

// Resume lets a paused run carry on. It reports whether there was a run.
func (t *Tracker) Resume() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.status.Running {
		return false
	}
	if t.resume != nil {
		close(t.resume)
		t.resume = nil
		t.status.Paused, t.status.Pausing = false, false
	}
	return true
}

// Stop ends the running run (paused or not) and waits until it is over.
// Documents already indexed stay indexed. It reports whether there was a
// run to stop, and in which mode it ran.
func (t *Tracker) Stop() (stopped bool, mode Mode) {
	t.mu.Lock()
	cancel, done := t.cancel, t.stopped
	running, mode := t.status.Running, t.status.Mode
	t.mu.Unlock()
	if !running || cancel == nil {
		return false, mode
	}
	cancel()
	<-done
	return true, mode
}

// Scan lists the archive in the background, to learn what is not indexed
// yet; it changes nothing in the catalog. It is a no-op while a run or
// another scan is going (a run lists the archive itself), and returns true
// if a scan was started.
func (t *Tracker) Scan(archive storage.FS) bool {
	t.mu.Lock()
	if t.status.Running || t.status.Scanning {
		t.mu.Unlock()
		return false
	}
	t.status.Scanning = true
	t.mu.Unlock()

	go func() {
		paths, err := Scan(context.Background(), archive)
		if err == nil {
			t.setPaths(paths)
		}
		t.mu.Lock()
		t.status.Scanning = false
		if err != nil {
			t.status.ScanErr = err.Error()
		}
		t.mu.Unlock()
	}()
	return true
}
