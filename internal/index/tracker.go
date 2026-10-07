package index

import (
	"context"
	"sync"
	"time"

	"docifier/internal/ocr"
	"docifier/internal/ollama"
	"docifier/internal/store"
)

// Status is a point-in-time snapshot of a Tracker's state, safe to read
// after the Tracker's mutex has been released.
type Status struct {
	Running    bool
	Done       int
	Total      int
	LastAdded  int
	LastErr    string
	StartedAt  time.Time
	FinishedAt time.Time
	HasRunOnce bool
}

// Tracker runs Sync in the background and exposes its progress, so the
// review UI can trigger a re-index and poll it without blocking on a single
// HTTP request (indexing a large archive can take a while).
type Tracker struct {
	mu     sync.Mutex
	status Status
}

func (t *Tracker) Snapshot() Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status
}

// Start kicks off a Sync run in a new goroutine unless one is already in
// progress, in which case it's a no-op. It returns true if a run was
// started.
func (t *Tracker) Start(db *store.DB, client *ollama.Client, ocrClient *ocr.Client, embedModel string, maxPages int, dpi float64, archiveRoot string) bool {
	t.mu.Lock()
	if t.status.Running {
		t.mu.Unlock()
		return false
	}
	t.status.Running = true
	t.status.Done = 0
	t.status.Total = 0
	t.status.LastErr = ""
	t.status.StartedAt = time.Now()
	t.mu.Unlock()

	go func() {
		added, err := Sync(context.Background(), db, client, ocrClient, embedModel, maxPages, dpi, archiveRoot, func(done, total int) {
			t.mu.Lock()
			t.status.Done = done
			t.status.Total = total
			t.mu.Unlock()
		})

		t.mu.Lock()
		t.status.Running = false
		t.status.HasRunOnce = true
		t.status.LastAdded = added
		t.status.FinishedAt = time.Now()
		if err != nil {
			t.status.LastErr = err.Error()
		}
		t.mu.Unlock()
	}()

	return true
}
