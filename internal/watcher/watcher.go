// Package watcher watches a folder for new, fully-written PDF files,
// whether the folder is on this machine or in a user's ownCloud.
package watcher

import (
	"context"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"docifier/internal/storage"
)

type Watcher struct {
	f  storage.FS
	mu sync.Mutex
	// seen holds the paths already dispatched, and when: each is handled
	// once while it stays in the folder. A path is forgotten once its file
	// has left (filed, deleted), so a new file of the same name later — the
	// same document dropped in again, a scanner's counter starting over —
	// is handled too.
	seen map[string]time.Time
}

// scanInterval is how often a folder on this machine is re-listed as a
// backstop alongside live fsnotify events. A var (not a const) so tests can
// shrink it. Bind-mounted folders (notably Docker Desktop's host↔container
// bridges) don't always deliver inotify events reliably, so relying on
// fsnotify alone can leave files sitting unprocessed indefinitely; this
// guarantees every file in the folder is picked up within one interval
// regardless.
var scanInterval = 20 * time.Second

// remoteScanInterval is how often an ownCloud folder is listed. It has no
// change events to react to, so this is the delay before a new scan is
// noticed.
var remoteScanInterval = 30 * time.Second

// Stability polling: a file is handled once its size and modification time
// have not changed for two consecutive checks, so a scan that is still being
// written is not read half-finished. Slower for ownCloud, where each check
// is a request.
var (
	localStableInterval  = 500 * time.Millisecond
	remoteStableInterval = 2 * time.Second
	stableChecks         = 120
)

// Run watches the top level of f for PDFs, waits for each to stop growing
// (scanners write incrementally), then calls handle exactly once per path
// for the lifetime of this call. handle receives the path relative to f's
// root. It picks up PDFs already sitting in the folder at startup and
// re-lists it periodically; for a folder on this machine it also reacts to
// live filesystem events. It blocks until ctx is cancelled or the folder can
// no longer be watched — the caller uses ctx to restart watching a different
// folder after the upload folder is reconfigured.
func Run(ctx context.Context, f storage.FS, handle func(rel string)) error {
	if u, ok := f.(*storage.Union); ok {
		return runUnion(ctx, u, handle)
	}
	w := &Watcher{f: f, seen: map[string]time.Time{}}
	if local, ok := f.(*storage.Local); ok {
		return w.runLocal(ctx, local, handle)
	}
	return w.runPolling(ctx, handle)
}

// runUnion watches each folder of a union on its own, as that kind of folder
// is best watched (events on this machine, polling in ownCloud), and reports
// files with the folder's name in front of their path. One folder that can't
// be watched doesn't stop the others.
func runUnion(ctx context.Context, u *storage.Union, handle func(rel string)) error {
	var wg sync.WaitGroup
	for _, m := range u.Mounts() {
		wg.Add(1)
		go func(m storage.Mount) {
			defer wg.Done()
			err := Run(ctx, m.FS, func(rel string) { handle(storage.Join(m.Name, rel)) })
			if err != nil {
				log.Printf("watcher for folder %s stopped: %v", m.Name, err)
			}
		}(m)
	}
	wg.Wait()
	return nil
}

func (w *Watcher) runPolling(ctx context.Context, handle func(rel string)) error {
	w.scan(ctx, handle)
	ticker := time.NewTicker(remoteScanInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			w.scan(ctx, handle)
		}
	}
}

func (w *Watcher) runLocal(ctx context.Context, local *storage.Local, handle func(rel string)) error {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer fw.Close()

	if err := fw.Add(local.Root()); err != nil {
		return err
	}

	w.scan(ctx, handle)

	ticker := time.NewTicker(scanInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			w.scan(ctx, handle)
		case event, ok := <-fw.Events:
			if !ok {
				return nil
			}
			if event.Op&(fsnotify.Create|fsnotify.Write) == 0 || !storage.IsPDF(event.Name) {
				continue
			}
			rel, err := filepath.Rel(local.Root(), event.Name)
			if err != nil || strings.Contains(rel, string(filepath.Separator)) {
				continue
			}
			w.dispatch(ctx, rel, handle)
		case err, ok := <-fw.Errors:
			if !ok {
				return nil
			}
			log.Printf("watcher error: %v", err)
		}
	}
}

// scan lists the folder and dispatches every PDF found. Already-dispatched
// paths are deduped via seen, so repeated calls only pick up genuinely new
// files; paths whose file is gone are forgotten (see seen).
func (w *Watcher) scan(ctx context.Context, handle func(rel string)) {
	listed := time.Now()
	entries, err := w.f.List(ctx, "")
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("scan upload folder: %v", err)
		}
		return
	}
	present := make(map[string]bool, len(entries))
	for _, e := range entries {
		if e.IsDir || !storage.IsPDF(e.Name) {
			continue
		}
		present[e.Name] = true
		w.dispatch(ctx, e.Name, handle)
	}
	w.forgetGone(present, listed)
}

// forgetGone forgets the dispatched paths missing from a listing taken at
// listed. Only those dispatched before it: a file that arrived while the
// folder was being listed may just not be in the listing yet.
func (w *Watcher) forgetGone(present map[string]bool, listed time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for rel, at := range w.seen {
		if !present[rel] && at.Before(listed) {
			delete(w.seen, rel)
		}
	}
}

func (w *Watcher) dispatch(ctx context.Context, rel string, handle func(rel string)) {
	w.mu.Lock()
	if _, ok := w.seen[rel]; ok {
		w.mu.Unlock()
		return
	}
	w.seen[rel] = time.Now()
	w.mu.Unlock()

	go func() {
		if waitUntilStable(ctx, w.f, rel) {
			handle(rel)
		} else {
			w.mu.Lock()
			delete(w.seen, rel)
			w.mu.Unlock()
		}
	}()
}

// waitUntilStable polls the file until its size and modification time stop
// changing for two consecutive checks. It gives up when the file vanishes,
// ctx ends, or after stableChecks checks.
func waitUntilStable(ctx context.Context, f storage.FS, rel string) bool {
	interval := localStableInterval
	if f.Kind() != storage.KindLocal {
		interval = remoteStableInterval
	}

	var last storage.Entry
	var haveLast bool
	stable := 0
	for i := 0; i < stableChecks; i++ {
		e, err := f.Stat(ctx, rel)
		if err != nil {
			return false
		}
		if e.Size > 0 && haveLast && e.Size == last.Size && e.ModTime.Equal(last.ModTime) {
			stable++
			if stable >= 2 {
				return true
			}
		} else {
			stable = 0
		}
		last, haveLast = e, true

		select {
		case <-ctx.Done():
			return false
		case <-time.After(interval):
		}
	}
	return haveLast && last.Size > 0
}
