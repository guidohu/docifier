// Package app owns the docifier process's live, mutable runtime state:
// which folders and Ollama models are configured, and the background
// watcher that reacts when they change. CLI flags only seed this on first
// run; after that, the settings UI is authoritative, and changes here take
// effect immediately without a restart.
package app

import (
	"context"
	"fmt"
	"log"
	"os"
	"sync"

	"docifier/internal/index"
	"docifier/internal/ocr"
	"docifier/internal/ollama"
	"docifier/internal/store"
	"docifier/internal/watcher"
)

type App struct {
	DB      *store.DB
	Tracker *index.Tracker

	// maxPages and renderDPI are static tuning knobs (CLI-flag only, like
	// pipeline.Pipeline.Cfg) rather than part of the user-editable Settings,
	// so they're set once here and never change at runtime.
	maxPages  int
	renderDPI float64

	mu          sync.RWMutex
	settings    store.Settings
	client      *ollama.Client
	ocrClient   *ocr.Client
	watchCancel context.CancelFunc

	// onNewFile is set once by main.go (to pipeline.Process) and invoked by
	// the watcher for each stable new PDF. A func field, not a direct
	// pipeline dependency, so this package doesn't need to import pipeline.
	onNewFile func(ctx context.Context, path string)
}

// Bootstrap is the set of CLI-flag-derived values used only to seed
// Settings the very first time the app runs (no settings row yet).
type Bootstrap struct {
	UploadDir   string
	ArchiveDir  string
	OllamaHost  string
	OCRHost     string
	VisionModel string
	EmbedModel  string
	MaxPages    int
	RenderDPI   float64
}

// New loads settings from the database, seeding any still-empty fields from
// boot (flags) on first run, and persisting the result.
func New(db *store.DB, boot Bootstrap) (*App, error) {
	s, err := db.GetSettings()
	if err != nil {
		return nil, fmt.Errorf("load settings: %w", err)
	}

	seeded := s
	if seeded.UploadDir == "" {
		seeded.UploadDir = boot.UploadDir
	}
	if seeded.ArchiveDir == "" {
		seeded.ArchiveDir = boot.ArchiveDir
	}
	if seeded.OllamaHost == "" {
		seeded.OllamaHost = boot.OllamaHost
	}
	if seeded.OCRHost == "" {
		seeded.OCRHost = boot.OCRHost
	}
	if seeded.VisionModel == "" {
		seeded.VisionModel = boot.VisionModel
	}
	if seeded.EmbedModel == "" {
		seeded.EmbedModel = boot.EmbedModel
	}
	if seeded != s {
		if err := db.SaveSettings(seeded); err != nil {
			return nil, fmt.Errorf("save seeded settings: %w", err)
		}
	}

	a := &App{
		DB:        db,
		Tracker:   &index.Tracker{},
		maxPages:  boot.MaxPages,
		renderDPI: boot.RenderDPI,
		settings:  seeded,
		client:    ollama.New(seeded.OllamaHost),
		ocrClient: ocr.New(seeded.OCRHost),
	}
	return a, nil
}

// SetHandler registers the callback invoked for every new, stable PDF.
// Must be called before Reconcile/Start.
func (a *App) SetHandler(f func(ctx context.Context, path string)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onNewFile = f
}

// Reprocess re-runs document processing for an existing file path — the
// same entry point the watcher uses for a brand new file — so a failed
// document can be retried without restarting the app or touching the file.
// No-op if no handler has been registered yet.
func (a *App) Reprocess(ctx context.Context, path string) {
	a.mu.RLock()
	handler := a.onNewFile
	a.mu.RUnlock()
	if handler != nil {
		handler(ctx, path)
	}
}

// Settings returns a copy of the current live settings.
func (a *App) Settings() store.Settings {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.settings
}

// Client returns the Ollama client for the current OllamaHost.
func (a *App) Client() *ollama.Client {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.client
}

// OCRClient returns the OCR sidecar client for the current OCRHost.
func (a *App) OCRClient() *ocr.Client {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.ocrClient
}

// Start applies the current settings for the first time: begins watching
// the upload folder and kicks off archive indexing, if configured.
func (a *App) Start() {
	a.reconcileWatcher()
	a.maybeIndex()
}

// Update validates and persists new settings, then applies whatever
// actually changed (restarting the watcher on a new upload folder,
// rebuilding the Ollama client on a new host, re-indexing on a new archive
// folder) — all without a process restart.
func (a *App) Update(next store.Settings) error {
	if next.UploadDir != "" {
		if err := os.MkdirAll(next.UploadDir, 0o755); err != nil {
			return fmt.Errorf("upload folder: %w", err)
		}
	}
	if next.ArchiveDir != "" {
		info, err := os.Stat(next.ArchiveDir)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("archive folder does not exist: %s", next.ArchiveDir)
		}
	}

	if err := a.DB.SaveSettings(next); err != nil {
		return fmt.Errorf("save settings: %w", err)
	}

	a.mu.Lock()
	prev := a.settings
	a.settings = next
	if prev.OllamaHost != next.OllamaHost {
		a.client = ollama.New(next.OllamaHost)
	}
	if prev.OCRHost != next.OCRHost {
		a.ocrClient = ocr.New(next.OCRHost)
	}
	a.mu.Unlock()

	if prev.UploadDir != next.UploadDir {
		a.reconcileWatcher()
	}
	if prev.ArchiveDir != next.ArchiveDir {
		a.maybeIndex()
	}
	return nil
}

func (a *App) maybeIndex() {
	a.SyncArchive()
}

// SyncArchive kicks off a background archive re-index with the current
// settings, unless one is already running (see index.Tracker.Start) or no
// archive folder is configured. It's how both an archive-folder change and
// the review UI's manual "sync" button trigger indexing.
func (a *App) SyncArchive() bool {
	s := a.Settings()
	if s.ArchiveDir == "" {
		return false
	}
	return a.Tracker.Start(a.DB, a.Client(), a.OCRClient(), s.EmbedModel, a.maxPages, a.renderDPI, s.ArchiveDir)
}

func (a *App) reconcileWatcher() {
	a.mu.Lock()
	if a.watchCancel != nil {
		a.watchCancel()
		a.watchCancel = nil
	}
	dir := a.settings.UploadDir
	handler := a.onNewFile
	a.mu.Unlock()

	if dir == "" || handler == nil {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("create upload dir %s: %v", dir, err)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	a.watchCancel = cancel
	a.mu.Unlock()

	go func() {
		log.Printf("watching %s for new PDFs", dir)
		if err := watcher.Run(ctx, dir, func(path string) {
			// A rejected file stays in the upload folder; the watcher's
			// startup scan must not quietly bring it back. Only a manual
			// Reprocess (which calls the handler directly) does.
			if status, err := a.DB.PendingStatus(path); err == nil && status == "rejected" {
				return
			}
			handler(context.Background(), path)
		}); err != nil {
			log.Printf("watcher for %s stopped: %v", dir, err)
		}
	}()
}
