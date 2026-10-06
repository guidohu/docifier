// Package extract turns a scanned PDF into structured, searchable content
// using a local vision-capable LLM (no separate OCR engine needed).
package extract

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"docifier/internal/ollama"
	"docifier/internal/pdfdoc"
)

type Document struct {
	DocType  string `json:"document_type"`
	DocDate  string `json:"document_date"`
	Summary  string `json:"summary"`
	FullText string `json:"full_text"`
	Language string `json:"language"`
}

const prompt = `You are reading a scanned document (shown below as page images) for a personal filing system.

Transcribe and understand it, then respond with ONLY a JSON object (no markdown fences, no commentary) with exactly these fields:
{
  "document_type": "short category, e.g. invoice, bank statement, medical report, contract, letter, receipt, insurance, tax, warranty, other",
  "document_date": "the document's own date in YYYY-MM-DD if determinable, else empty string",
  "summary": "one or two sentences: sender/issuer, recipient if relevant, and what it's about",
  "full_text": "a faithful plain-text transcription of the document's content, as complete as practical",
  "language": "ISO 639-1 code of the document's language, e.g. en, de, fr"
}

Here is any text layer already embedded in the PDF, which may be empty or unreliable — use it as a hint only, trust the images:
---
%s
---`

// Extract renders the document's pages and asks the vision model to read
// and structure them. onProgress, if non-nil, is called with the number of
// tokens generated so far as the (potentially minutes-long) model call
// streams its response.
func Extract(ctx context.Context, client *ollama.Client, visionModel, path string, maxPages int, dpi float64, onProgress func(tokens int)) (*Document, [][]byte, error) {
	pages, err := pdfdoc.Extract(path, dpi, maxPages)
	if err != nil {
		return nil, nil, fmt.Errorf("render pdf: %w", err)
	}
	if len(pages) == 0 {
		return nil, nil, fmt.Errorf("pdf has no pages")
	}

	var textHint strings.Builder
	images := make([][]byte, 0, len(pages))
	for _, p := range pages {
		images = append(images, p.PNG)
		if strings.TrimSpace(p.Text) != "" {
			textHint.WriteString(p.Text)
			textHint.WriteString("\n")
		}
	}

	fullPrompt := fmt.Sprintf(prompt, textHint.String())

	// jsonMode (Ollama's grammar-constrained decoding) is deliberately off
	// here: combined with image input, some vision models terminate with
	// zero generated tokens instead of valid JSON. The prompt already
	// demands JSON-only output, and cleanJSON strips the markdown fences
	// models sometimes wrap it in regardless.
	resp, err := client.Generate(ctx, visionModel, fullPrompt, images, false, onProgress)
	if err != nil {
		return nil, nil, fmt.Errorf("vision model: %w", err)
	}

	var doc Document
	if err := json.Unmarshal([]byte(cleanJSON(resp)), &doc); err != nil {
		return nil, nil, fmt.Errorf("parse vision model output as JSON: %w (raw: %s)", err, truncate(resp, 500))
	}

	return &doc, images, nil
}

// cleanJSON strips markdown code fences some models wrap JSON in, despite
// being asked not to.
func cleanJSON(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
