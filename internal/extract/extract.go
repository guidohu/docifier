// Package extract turns a scanned PDF into searchable text: a dedicated
// OCR engine reads each page's text. There is no LLM involved — not for
// OCR (a vision model reading a rendered page image is slower, costlier,
// and less reliable than a dedicated OCR model), and not for classifying
// the result either, since that's one more LLM call that can fail or get
// OOM-killed for every single document. Document type is borrowed from the
// most similar already-filed document (see suggest.GuessDocType); date and
// summary come from one short text-only model call (see suggest.Analyze),
// with cheap heuristics from the text itself (GuessDocDate, Preview) as the
// fallback when that call fails.
package extract

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"docifier/internal/ocr"
	"docifier/internal/pdfdoc"
)

// Document bundles a document's extracted text with its metadata, none of
// it from a page-image model: DocType is a best-effort guess (see
// suggest.GuessDocType), DocDate and Summary come from suggest.Analyze or,
// failing that, GuessDocDate and Preview.
type Document struct {
	DocType  string
	DocDate  string
	Summary  string
	FullText string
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
// the rendered page images themselves.
func ExtractText(ctx context.Context, ocrClient *ocr.Client, path string, maxPages int, dpi float64) (string, [][]byte, error) {
	pages, err := pdfdoc.Extract(path, dpi, maxPages)
	if err != nil {
		return "", nil, fmt.Errorf("render pdf: %w", err)
	}
	if len(pages) == 0 {
		return "", nil, fmt.Errorf("pdf has no pages")
	}

	var fullText strings.Builder
	images := make([][]byte, 0, len(pages))
	for _, p := range pages {
		images = append(images, p.PNG)

		text := strings.TrimSpace(p.Text)
		if len(text) < minEmbeddedTextLen {
			ocrText, err := ocrClient.Recognize(ctx, p.PNG)
			if err != nil {
				return "", nil, fmt.Errorf("ocr page %d: %w", p.Number, err)
			}
			text = strings.TrimSpace(ocrText)
		}
		if text != "" {
			fullText.WriteString(text)
			fullText.WriteString("\n\n")
		}
	}

	return strings.TrimSpace(fullText.String()), images, nil
}

var (
	isoDateRe    = regexp.MustCompile(`\b(20\d{2})-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])\b`)
	dottedDateRe = regexp.MustCompile(`\b(0[1-9]|[12]\d|3[01])\.(0[1-9]|1[0-2])\.(20\d{2})\b`)
)

// GuessDocDate does a best-effort, LLM-free scan of OCR'd text for the
// document's own date: the first ISO-style (YYYY-MM-DD) date if there is
// one, else the first German-style (DD.MM.YYYY) date, else "". It's a
// heuristic, not a classifier — good enough for display and for grouping
// by rough recency, not guaranteed correct.
func GuessDocDate(text string) string {
	if m := isoDateRe.FindStringSubmatch(text); m != nil {
		return m[1] + "-" + m[2] + "-" + m[3]
	}
	if m := dottedDateRe.FindStringSubmatch(text); m != nil {
		return m[3] + "-" + m[2] + "-" + m[1]
	}
	return ""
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
