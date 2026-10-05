// Package watcher watches a directory for new, fully-written PDF files.
package watcher

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

type Watcher struct {
	mu   sync.Mutex
	seen map[string]bool
}

// scanInterval is how often the directory is re-listed as a backstop
// alongside live fsnotify events. A var (not a const) so tests can shrink
// it. Bind-mounted folders (notably Docker Desktop's host↔container
// bridges) don't always deliver inotify events reliably, so relying on
// fsnotify alone can leave files sitting unprocessed indefinitely; this
// guarantees every file in dir is picked up within one interval regardless.
var scanInterval = 20 * time.Second

// Run watches dir for PDFs, waits for each to stop growing (scanners write
// incrementally), then calls handle exactly once per path for the lifetime
// of this call. It picks up PDFs already sitting in dir at startup, reacts
// to live filesystem events, and also re-scans dir periodically as a
// backstop in case an event is missed. It blocks until ctx is cancelled or
// dir can no longer be watched — the caller uses ctx to restart watching a
// different directory after the upload folder is reconfigured.
func Run(ctx context.Context, dir string, handle func(path string)) error {
	w := &Watcher{seen: map[string]bool{}}
	return w.run(ctx, dir, handle)
}

func (w *Watcher) run(ctx context.Context, dir string, handle func(path string)) error {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer fw.Close()

	if err := fw.Add(dir); err != nil {
		return err
	}

	w.scan(dir, handle)

	ticker := time.NewTicker(scanInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			w.scan(dir, handle)
		case event, ok := <-fw.Events:
			if !ok {
				return nil
			}
			if event.Op&(fsnotify.Create|fsnotify.Write) == 0 || !isPDF(event.Name) {
				continue
			}
			w.dispatch(event.Name, handle)
		case err, ok := <-fw.Errors:
			if !ok {
				return nil
			}
			log.Printf("watcher error: %v", err)
		}
	}
}

// scan lists dir and dispatches every PDF found. Already-dispatched paths
// are deduped via seen, so repeated calls only pick up genuinely new files.
func (w *Watcher) scan(dir string, handle func(path string)) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		log.Printf("scan %s: %v", dir, err)
		return
	}
	for _, e := range entries {
		if e.IsDir() || !isPDF(e.Name()) {
			continue
		}
		w.dispatch(filepath.Join(dir, e.Name()), handle)
	}
}

func (w *Watcher) dispatch(path string, handle func(path string)) {
	w.mu.Lock()
	if w.seen[path] {
		w.mu.Unlock()
		return
	}
	w.seen[path] = true
	w.mu.Unlock()

	go func() {
		if waitUntilStable(path) {
			handle(path)
		} else {
			w.mu.Lock()
			delete(w.seen, path)
			w.mu.Unlock()
		}
	}()
}

// waitUntilStable polls path's size until it stops changing for two
// consecutive checks, so we don't read a scan mid-write. Gives up after ~60s.
func waitUntilStable(path string) bool {
	var lastSize int64 = -1
	stableCount := 0
	for i := 0; i < 120; i++ {
		info, err := os.Stat(path)
		if err != nil {
			return false
		}
		if info.Size() > 0 && info.Size() == lastSize {
			stableCount++
			if stableCount >= 2 {
				return true
			}
		} else {
			stableCount = 0
		}
		lastSize = info.Size()
		time.Sleep(500 * time.Millisecond)
	}
	return lastSize > 0
}

func isPDF(name string) bool {
	if strings.HasPrefix(filepath.Base(name), ".") {
		return false
	}
	return strings.EqualFold(filepath.Ext(name), ".pdf")
}
