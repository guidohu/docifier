// Package pipeline wires extraction, retrieval and suggestion together for
// a single incoming document.
package pipeline

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"docifier/internal/app"
	"docifier/internal/config"
	"docifier/internal/extract"
	"docifier/internal/store"
	"docifier/internal/suggest"
)

// progressInterval throttles how often a streaming model call's
// token-by-token progress gets written to the database: a few-thousand-
// token generation would otherwise turn into a few-thousand SQLite writes
// competing with the single shared connection, for no benefit to anyone
// polling the review queue every few seconds.
const progressInterval = time.Second

type Pipeline struct {
	App *app.App
	Cfg *config.Config // static tuning knobs only: MaxPagesForVision, RenderDPI, TopK*
}

// Process extracts, embeds and suggests a destination for the PDF at path,
// then enqueues it in the pending-review table. Errors are recorded against
// the item (so they're visible in the review UI) rather than returned,
// since this runs from a background watcher goroutine with no caller to
// report to. Settings (models, archive dir) are read fresh on each call, so
// a change made in the UI mid-run takes effect on the next document.
func (p *Pipeline) Process(ctx context.Context, path string) {
	log.Printf("processing %s", path)

	db := p.App.DB
	client := p.App.Client()
	settings := p.App.Settings()

	// Visible in the review queue the moment processing starts, not only
	// once it finishes — extraction alone can take anywhere from seconds
	// to a couple of minutes on CPU, during which the file would otherwise
	// have no record in the database at all.
	if _, err := db.MarkProcessing(path); err != nil {
		log.Printf("mark processing %s: %v", path, err)
	}

	setStage(db, path, "extract", "")
	doc, images, err := extract.Extract(ctx, client, settings.VisionModel, path, p.Cfg.MaxPagesForVision, p.Cfg.RenderDPI,
		progressReporter(db, path, "extract"))
	if err != nil {
		log.Printf("extract %s: %v", path, err)
		p.recordError(path, "extract", err.Error())
		return
	}

	embedText := doc.FullText
	if strings.TrimSpace(embedText) == "" {
		embedText = doc.Summary
	}
	setStage(db, path, "embed", "")
	embedding, err := client.Embed(ctx, settings.EmbedModel, embedText)
	if err != nil {
		log.Printf("embed %s: %v", path, err)
		p.recordError(path, "embed", err.Error())
		return
	}

	setStage(db, path, "catalog", "")
	catalog, err := db.AllCatalogEntries()
	if err != nil {
		log.Printf("load catalog: %v", err)
		p.recordError(path, "catalog", err.Error())
		return
	}
	corrections, err := db.AllCorrections()
	if err != nil {
		log.Printf("load corrections: %v", err)
		corrections = nil
	}

	neighbors := suggest.Neighbors(catalog, embedding, p.Cfg.TopKNeighbors)

	setStage(db, path, "suggest", "")
	sg, err := suggest.Suggest(ctx, client, settings.VisionModel, doc, embedding, neighbors, corrections, p.Cfg.TopKCorrections,
		progressReporter(db, path, "suggest"))
	if err != nil {
		log.Printf("suggest %s: %v", path, err)
		p.recordError(path, "suggest", err.Error())
		return
	}

	var thumb []byte
	if len(images) > 0 {
		thumb = images[0]
	}

	_, err = db.InsertPending(store.PendingItem{
		SourcePath:        path,
		ExtractedText:     doc.FullText,
		DocType:           doc.DocType,
		DocDate:           doc.DocDate,
		Summary:           doc.Summary,
		SuggestedDir:      sg.SuggestedDir,
		SuggestedFilename: sg.SuggestedFilename,
		Rationale:         sg.Rationale,
		Confidence:        sg.Confidence,
		ThumbnailPNG:      thumb,
	})
	if err != nil {
		log.Printf("insert pending %s: %v", path, err)
		return
	}

	log.Printf("queued for review: %s -> %s/%s (confidence %.2f)", path, sg.SuggestedDir, sg.SuggestedFilename, sg.Confidence)
}

func (p *Pipeline) recordError(path, stage, msg string) {
	if _, err := p.App.DB.InsertPending(store.PendingItem{SourcePath: path, Error: msg, ErrorStage: stage}); err != nil {
		log.Printf("record error for %s: %v", path, err)
	}
}

func setStage(db *store.DB, path, stage, detail string) {
	if err := db.SetStage(path, stage, detail); err != nil {
		log.Printf("set stage %s for %s: %v", stage, path, err)
	}
}

// progressReporter turns a streaming Generate call's per-token callback
// into throttled, human-readable progress written to the processing item's
// row, so the review queue can show it's actively moving rather than
// stuck. Rate-limited to progressInterval regardless of how often it's
// called, since a model can emit thousands of tokens over several minutes.
func progressReporter(db *store.DB, path, stage string) func(tokens int) {
	start := time.Now()
	var last time.Time
	return func(tokens int) {
		now := time.Now()
		if now.Sub(last) < progressInterval {
			return
		}
		last = now
		setStage(db, path, stage, fmt.Sprintf("%d tokens generated (%ds)", tokens, int(now.Sub(start).Seconds())))
	}
}
