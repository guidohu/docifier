// Command docifier watches a scanner's upload folder, OCRs each new PDF via
// a dedicated local OCR sidecar, classifies it with a local text LLM, and
// suggests where it belongs in an existing document archive. Nothing is
// moved until the user accepts the suggestion in the local review UI.
//
// Upload/archive folders and the Ollama models are editable at runtime via
// the Settings UI; CLI flags only seed those values the very first time the
// app runs. If they're never set at all (no flags, fresh database), the UI
// shows a setup wizard instead of failing to start.
package main

import (
	"log"
	"net/http"

	"docifier/internal/app"
	"docifier/internal/config"
	"docifier/internal/pipeline"
	"docifier/internal/review"
	"docifier/internal/store"
)

func main() {
	cfg := config.Parse()

	db, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer db.Close()

	a, err := app.New(db, app.Bootstrap{
		UploadDir:   cfg.UploadDir,
		ArchiveDir:  cfg.ArchiveDir,
		OllamaHost:  cfg.OllamaHost,
		OCRHost:     cfg.OCRHost,
		VisionModel: cfg.VisionModel,
		EmbedModel:  cfg.EmbedModel,
		MaxPages:    cfg.MaxPagesForVision,
		RenderDPI:   cfg.RenderDPI,
	})
	if err != nil {
		log.Fatalf("initialize app: %v", err)
	}

	pl := &pipeline.Pipeline{App: a, Cfg: cfg}
	a.SetHandler(pl.Process)

	if a.Settings().Configured() {
		a.Start()
	} else {
		log.Printf("not configured yet — open the Settings page in the UI to set it up")
	}

	srv := &review.Server{App: a}
	log.Printf("review UI listening on http://localhost%s", cfg.HTTPAddr)
	if err := http.ListenAndServe(cfg.HTTPAddr, srv.Handler()); err != nil {
		log.Fatalf("http server: %v", err)
	}
}
