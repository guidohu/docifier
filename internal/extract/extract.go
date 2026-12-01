// Package extract turns a scanned PDF into searchable text: a dedicated
// OCR engine reads each page's text. There is no LLM involved — not for
// OCR (a vision model reading a rendered page image is slower, costlier,
// and less reliable than a dedicated OCR model), and not for classifying
// the result either, since that's one more LLM call that can fail or get
// OOM-killed for every single document. Document type is borrowed from the
// most similar already-filed document (see suggest.GuessDocType); date and
// summary come from one short text-only model call (see suggest.Analyze),
// with cheap heuristics from the text itself (FindDates, Preview) as the
// fallback when that call fails.
package extract

import (
	"context"
	"fmt"
	"os"
	"strings"

	"docifier/internal/ocr"
	"docifier/internal/pdfdoc"
	"docifier/internal/timing"
)

// Document bundles a document's extracted text with its metadata, none of
// it from a page-image model: DocType is a best-effort guess (see
// suggest.GuessDocType), DocDate and Summary come from suggest.Analyze or,
// failing that, FindDates and Preview.
type Document struct {
	DocType string
	// DocDate is the most likely date (Dates[0]), "" if there is none.
	DocDate string
	// Dates are the dates the document could be filed under, most likely
	// first; the user picks one in the review UI.
	Dates    []DateCandidate
	Summary  string
	FullText string
}

// DateCandidate is one date found in a document that could serve as its
// filing date, with how likely the model thinks that is.
type DateCandidate struct {
	Date        string  `json:"date"` // YYYY-MM-DD
	Label       string  `json:"label,omitempty"`
	Probability float64 `json:"probability"` // 0-1; 0 when unknown (e.g. found by regex)
}

// minEmbeddedTextLen is the length above which a page's PDF-embedded text
// layer is trusted outright instead of running it through the OCR sidecar:
// a short non-empty string is usually noise (a page number, a stray
// watermark glyph) rather than a real text layer, since pure scans
// sometimes carry a handful of embedded glyphs despite having no real
// digital text.
const minEmbeddedTextLen = 20

// ExtractText renders the document's pages and returns each page's text —
// trusting the PDF's own embedded text layer where it looks substantial,
// otherwise running the rendered page image through the OCR sidecar — plus
// the rendered page images themselves. rec, if not nil, is told how long
// rendering and OCR took and how many pages were read.
func ExtractText(ctx context.Context, ocrClient *ocr.Client, path string, maxPages int, dpi float64, rec *timing.Recorder) (string, [][]byte, error) {
	r, err := Read(ctx, ocrClient, path, maxPages, dpi, false, rec)
	return r.Text, r.Images, err
}

// Result is what Read got out of a document.
type Result struct {
	Text   string
	Images [][]byte // the rendered pages, PNG
	// Layout is, for each page that went through OCR, the lines it read
	// and where they are: what SearchablePDF makes a text layer from. Only
	// filled when Read is asked for it.
	Layout []ocr.LayerPage
}

// Read is ExtractText, and with layout set it also keeps where on each
// OCR'd page the text was read (Result.Layout).
func Read(ctx context.Context, ocrClient *ocr.Client, path string, maxPages int, dpi float64, layout bool, rec *timing.Recorder) (Result, error) {
	start := rec.Begin(timing.Render)
	pages, err := pdfdoc.Extract(path, dpi, maxPages)
	rec.Since(timing.Render, start)
	if err != nil {
		return Result{}, fmt.Errorf("render pdf: %w", err)
	}
	if len(pages) == 0 {
		return Result{}, fmt.Errorf("pdf has no pages")
	}

	texts := make([]string, len(pages))
	images := make([][]byte, 0, len(pages))
	// Pages without a usable text layer all go to the OCR sidecar in one
	// request, which reads them together faster than one at a time.
	var ocrIdx []int
	var ocrPNGs [][]byte
	for i, p := range pages {
		images = append(images, p.PNG)
		texts[i] = strings.TrimSpace(p.Text)
		if needsOCR(texts[i]) {
			ocrIdx = append(ocrIdx, i)
			ocrPNGs = append(ocrPNGs, p.PNG)
		}
	}
	rec.SetPages(len(pages), len(ocrPNGs))
	var res Result
	if len(ocrPNGs) > 0 {
		start := rec.Begin(timing.OCR)
		var ocrTexts []string
		if layout {
			var read []ocr.Page
			read, err = ocrClient.RecognizeLayout(ctx, ocrPNGs)
			for j, p := range read {
				ocrTexts = append(ocrTexts, p.Text)
				res.Layout = append(res.Layout, ocr.LayerPage{Index: pages[ocrIdx[j]].Number, Page: p})
			}
		} else {
			ocrTexts, err = ocrClient.RecognizeBatch(ctx, ocrPNGs)
		}
		rec.Since(timing.OCR, start)
		if err != nil {
			return Result{}, fmt.Errorf("ocr %s: %w", pageList(pages, ocrIdx), err)
		}
		for j, i := range ocrIdx {
			texts[i] = strings.TrimSpace(ocrTexts[j])
		}
	}

	var fullText strings.Builder
	for _, text := range texts {
		if text != "" {
			fullText.WriteString(text)
			fullText.WriteString("\n\n")
		}
	}

	res.Text = strings.TrimSpace(fullText.String())
	res.Images = images
	return res, nil
}

// needsOCR reports whether a page's embedded text (trimmed) is too little
// to trust, so the page is read by OCR instead.
func needsOCR(embedded string) bool {
	return len(embedded) < minEmbeddedTextLen
}

// searchableChunk is how many pages past those Read already read are
// rendered and sent to OCR at a time by SearchablePDF: enough for the OCR
// engine to batch them, few enough to keep the page images in memory small
// for a long document.
const searchableChunk = 8

// SearchablePDF returns the PDF at path with an invisible text layer on
// each page that has no text of its own, so it can be searched and its
// text copied, or nil when there is nothing to add (every page has text
// already, or OCR found none). known is Result.Layout of a Read of the
// same file with this maxPages and dpi; those pages aren't read again, the
// rest of the document is. rec, if not nil, is told how long it took.
func SearchablePDF(ctx context.Context, ocrClient *ocr.Client, path string, maxPages int, dpi float64, known []ocr.LayerPage, rec *timing.Recorder) ([]byte, error) {
	start := rec.Begin(timing.TextLayer)
	defer rec.Since(timing.TextLayer, start)

	layout := append([]ocr.LayerPage(nil), known...)
	if maxPages > 0 {
		// Only pages without text of their own are rendered and read.
		texts, err := pdfdoc.Texts(path, maxPages)
		if err != nil {
			return nil, err
		}
		var todo []int
		for i, text := range texts {
			if needsOCR(strings.TrimSpace(text)) {
				todo = append(todo, maxPages+i)
			}
		}
		for len(todo) > 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			chunk := todo[:min(searchableChunk, len(todo))]
			todo = todo[len(chunk):]
			pngs, err := pdfdoc.Render(path, dpi, chunk)
			if err != nil {
				return nil, fmt.Errorf("render pdf: %w", err)
			}
			read, err := ocrClient.RecognizeLayout(ctx, pngs)
			if err != nil {
				return nil, fmt.Errorf("ocr %s: %w", pageNumbers(chunk), err)
			}
			for j, p := range read {
				layout = append(layout, ocr.LayerPage{Index: chunk[j], Page: p})
			}
		}
	}

	var withText []ocr.LayerPage
	for _, p := range layout {
		if len(p.Lines) > 0 {
			withText = append(withText, p)
		}
	}
	if len(withText) == 0 {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ocrClient.AddTextLayer(ctx, data, withText)
}

// pageList names the pages at idx for an error message: "page 2" or
// "pages 1, 3".
func pageList(pages []pdfdoc.Page, idx []int) string {
	nums := make([]int, len(idx))
	for j, i := range idx {
		nums[j] = pages[i].Number
	}
	return pageNumbers(nums)
}

// pageNumbers names pages by number for an error message: "page 2" or
// "pages 1, 3".
func pageNumbers(nums []int) string {
	s := make([]string, len(nums))
	for j, n := range nums {
		s[j] = fmt.Sprint(n)
	}
	if len(s) == 1 {
		return "page " + s[0]
	}
	return "pages " + strings.Join(s, ", ")
}

// Preview returns a short, cheap stand-in for a document summary: just the
// start of the OCR'd text with whitespace collapsed, not anything
// generated. Returns "" for empty input.
func Preview(text string, maxLen int) string {
	collapsed := strings.Join(strings.Fields(text), " ")
	if len(collapsed) <= maxLen {
		return collapsed
	}
	return strings.TrimSpace(collapsed[:maxLen]) + "…"
}
