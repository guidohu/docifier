// Package pipeline wires extraction, retrieval and suggestion together for
// a single incoming document.
package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"docifier/internal/app"
	"docifier/internal/config"
	"docifier/internal/extract"
	"docifier/internal/ollama"
	"docifier/internal/storage"
	"docifier/internal/store"
	"docifier/internal/suggest"
	"docifier/internal/timing"
)

// progressInterval throttles how often a streaming model call's
// token-by-token progress gets written to the database: a few-thousand-
// token generation would otherwise turn into a few-thousand SQLite writes
// competing with the single shared connection, for no benefit to anyone
// polling the review queue every few seconds.
const progressInterval = time.Second

// previewLen caps the cheap, LLM-free text preview used as the document's
// summary when the analysis model call fails (see extract.Preview).
const previewLen = 240

// analysisChars is how much of the document's OCR text the model reads to
// find the document's own date and write its summary: the start of a
// document (letterhead, subject line, date) is where both live, and a
// bounded prompt keeps the call fast and within the model's context.
const analysisChars = 2000

type Pipeline struct {
	App *app.App
	Cfg *config.Config // static tuning knobs only: MaxPagesForVision, RenderDPI, TopK*
}

// Process extracts, embeds and suggests a destination for a PDF in user's
// upload folder (path is relative to that folder), then enqueues it in the
// pending-review table. Errors are recorded against
// the item (so they're visible in the review UI) rather than returned,
// since this runs from a background watcher goroutine with no caller to
// report to. Settings (models, archive dir) are read fresh on each call, so
// a change made in the UI mid-run takes effect on the next document.
func (p *Pipeline) Process(ctx context.Context, user, path string) {
	log.Printf("processing %s for %s", path, user)

	db := p.App.DB
	client := p.App.Client()
	models := p.App.Models()
	upload := p.App.User(user).Upload()

	// Visible in the review queue the moment processing starts, not only
	// once it finishes — extraction alone can take anywhere from seconds
	// to a couple of minutes on CPU, during which the file would otherwise
	// have no record in the database at all.
	if _, err := db.MarkProcessing(user, path); err != nil {
		log.Printf("mark processing %s: %v", path, err)
	}

	// How long each step takes, for the statistics in Settings. Kept for a
	// document that fails part way too: the steps it got through still
	// took that long.
	rec := timing.New()
	defer func() {
		if err := db.RecordProcessing(user, store.StatsReview, path, rec); err != nil {
			log.Printf("record statistics for %s: %v", path, err)
		}
	}()

	setStage(db, user, path, "extract")
	if upload == nil {
		p.recordError(user, path, "extract", "the input folder is not available — check it in Settings")
		return
	}
	// The renderer needs a file on this machine: the file itself for a
	// folder on the server, a temporary download for ownCloud.
	start := time.Now()
	local, cleanup, err := storage.Fetch(ctx, upload, path)
	rec.Since(timing.Fetch, start)
	if err != nil {
		log.Printf("fetch %s: %v", path, err)
		p.recordError(user, path, "extract", err.Error())
		return
	}
	defer cleanup()

	fullText, images, err := extract.ExtractText(ctx, p.App.OCRClient(), local, p.Cfg.MaxPagesForVision, p.Cfg.RenderDPI, rec)
	if err != nil {
		log.Printf("extract %s: %v", path, err)
		p.recordError(user, path, "extract", err.Error())
		return
	}

	setStage(db, user, path, "embed")
	start = time.Now()
	embedding, err := client.Embed(ctx, models.EmbedModel, fullText)
	rec.Since(timing.Embed, start)
	if err != nil {
		log.Printf("embed %s: %v", path, err)
		p.recordError(user, path, "embed", err.Error())
		return
	}

	setStage(db, user, path, "catalog")
	start = time.Now()
	catalog, err := db.AllCatalogEntries(user)
	if err != nil {
		rec.Since(timing.Retrieve, start)
		log.Printf("load catalog: %v", err)
		p.recordError(user, path, "catalog", err.Error())
		return
	}
	corrections, err := db.AllCorrections(user)
	if err != nil {
		log.Printf("load corrections: %v", err)
		corrections = nil
	}

	neighbors := suggest.Neighbors(catalog, embedding, p.Cfg.TopKNeighbors)

	// Doc type is borrowed from whichever already-known document is most
	// similar (see suggest.GuessDocType) rather than classified by an LLM.
	// Date and summary come from one short LLM call over the start of the
	// text; if it fails or the model isn't sure, fall back to cheap text
	// heuristics (extract.FindDates, extract.Preview) so a flaky model
	// call doesn't lose the whole document.
	doc := &extract.Document{
		DocType:  suggest.GuessDocType(neighbors, embedding, corrections, p.Cfg.TopKCorrections),
		FullText: fullText,
	}
	rec.Since(timing.Retrieve, start)

	setStage(db, user, path, "analyze")
	start = time.Now()
	analysis, err := suggest.Analyze(ctx, client, models.VisionModel, fullText, analysisChars,
		progressReporter(db, user, path, "analyze"))
	rec.Since(timing.Analyze, start)
	if err != nil {
		log.Printf("analyze %s: %v (falling back to dates found in the text)", path, err)
	}
	// On a model failure Analyze still returns the dates it found in the
	// text itself, so those are used either way.
	doc.Dates, doc.Summary = analysis.Dates, analysis.Summary
	if len(doc.Dates) > 0 {
		doc.DocDate = doc.Dates[0].Date
	}
	if doc.Summary == "" {
		doc.Summary = extract.Preview(fullText, previewLen)
	}

	setStage(db, user, path, "suggest")
	start = time.Now()
	sg, err := suggest.Suggest(ctx, client, models.VisionModel, doc, embedding, neighbors, corrections, p.Cfg.TopKCorrections, p.Cfg.MaxDirCandidates,
		progressReporter(db, user, path, "suggest"))
	rec.Since(timing.Suggest, start)
	if err != nil {
		log.Printf("suggest %s: %v", path, err)
		p.recordError(user, path, "suggest", err.Error())
		return
	}

	start = time.Now()
	var thumb []byte
	if len(images) > 0 {
		thumb = images[0]
	}

	candidatesJSON, err := json.Marshal(sg.Candidates)
	if err != nil {
		log.Printf("marshal candidates for %s: %v", path, err)
	}

	neighborsJSON, err := json.Marshal(sg.Neighbors)
	if err != nil {
		log.Printf("marshal neighbors for %s: %v", path, err)
	}

	dateOptionsJSON, err := json.Marshal(sg.DateOptions)
	if err != nil {
		log.Printf("marshal date options for %s: %v", path, err)
	}

	// Every prompt sent to a language model, exactly as sent, for the
	// "Why this suggestion?" view.
	prompts := []suggest.Prompt{analysis.Prompt, sg.Prompt}
	promptsJSON, err := json.Marshal(prompts)
	if err != nil {
		log.Printf("marshal prompts for %s: %v", path, err)
	}

	_, err = db.InsertPending(user, store.PendingItem{
		SourcePath:        path,
		ExtractedText:     doc.FullText,
		DocType:           doc.DocType,
		DocDate:           doc.DocDate,
		Summary:           doc.Summary,
		SuggestedDir:      sg.SuggestedDir,
		SuggestedFilename: sg.SuggestedFilename,
		CandidatesJSON:    string(candidatesJSON),
		NeighborsJSON:     string(neighborsJSON),
		DateOptionsJSON:   string(dateOptionsJSON),
		PromptsJSON:       string(promptsJSON),
		Rationale:         sg.Rationale,
		Confidence:        sg.Confidence,
		ThumbnailPNG:      thumb,
	})
	rec.Since(timing.Save, start)
	if err != nil {
		log.Printf("insert pending %s: %v", path, err)
		return
	}

	log.Printf("queued for review: %s -> %s/%s (confidence %.2f)", path, sg.SuggestedDir, sg.SuggestedFilename, sg.Confidence)
}

func (p *Pipeline) recordError(user, path, stage, msg string) {
	if _, err := p.App.DB.InsertPending(user, store.PendingItem{SourcePath: path, Error: msg, ErrorStage: stage}); err != nil {
		log.Printf("record error for %s: %v", path, err)
	}
}

// setStage transitions to a new pipeline stage, clearing whatever detail,
// progress and streamed output belonged to the previous one.
func setStage(db *store.DB, user, path, stage string) {
	if err := db.SetStage(user, path, stage, "", 0, ""); err != nil {
		log.Printf("set stage %s for %s: %v", stage, path, err)
	}
}

// progressReporter turns a streaming Generate call's per-token callback
// into throttled progress written to the processing item's row: an
// approximate completion fraction (tokens generated against the model's
// token budget — an estimate of generation effort, not literally how much
// of the input document has been read), a human-readable detail string,
// and the full response text streamed so far, so the review queue can show
// the model's output being written live in a "Details" view. Rate-limited
// to progressInterval regardless of how often it's called, since a model
// can emit thousands of tokens over several minutes.
func progressReporter(db *store.DB, user, path, stage string) func(tokens int, textSoFar string) {
	start := time.Now()
	var last time.Time
	return func(tokens int, textSoFar string) {
		now := time.Now()
		if now.Sub(last) < progressInterval {
			return
		}
		last = now
		progress := float64(tokens) / float64(ollama.DefaultNumPredict)
		if progress > 0.97 {
			progress = 0.97
		}
		detail := fmt.Sprintf("%d tokens generated (%ds)", tokens, int(now.Sub(start).Seconds()))
		if err := db.SetStage(user, path, stage, detail, progress, textSoFar); err != nil {
			log.Printf("set stage %s for %s: %v", stage, path, err)
		}
	}
}
