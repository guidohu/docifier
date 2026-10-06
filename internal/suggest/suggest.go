// Package suggest proposes a destination folder and filename for a newly
// scanned document, grounded in the user's existing archive structure and
// past corrections, via retrieval over local embeddings.
package suggest

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"docifier/internal/extract"
	"docifier/internal/ollama"
	"docifier/internal/store"
	"docifier/internal/vec"
)

type Suggestion struct {
	SuggestedDir      string  `json:"suggested_dir"`
	SuggestedFilename string  `json:"suggested_filename"`
	Rationale         string  `json:"rationale"`
	Confidence        float64 `json:"confidence"`
}

type scored struct {
	entry store.CatalogEntry
	score float64
}

// Neighbors returns the k catalog entries whose embeddings are most similar
// to the query embedding.
func Neighbors(entries []store.CatalogEntry, query []float32, k int) []store.CatalogEntry {
	scoredEntries := make([]scored, 0, len(entries))
	for _, e := range entries {
		if len(e.Embedding) == 0 {
			continue
		}
		scoredEntries = append(scoredEntries, scored{e, vec.Cosine(query, vec.Decode(e.Embedding))})
	}
	sort.Slice(scoredEntries, func(i, j int) bool { return scoredEntries[i].score > scoredEntries[j].score })

	if k > len(scoredEntries) {
		k = len(scoredEntries)
	}
	out := make([]store.CatalogEntry, k)
	for i := 0; i < k; i++ {
		out[i] = scoredEntries[i].entry
	}
	return out
}

type scoredCorrection struct {
	c     store.Correction
	score float64
}

func similarCorrections(all []store.Correction, query []float32, k int) []store.Correction {
	scoredC := make([]scoredCorrection, 0, len(all))
	for _, c := range all {
		if len(c.Embedding) == 0 {
			continue
		}
		scoredC = append(scoredC, scoredCorrection{c, vec.Cosine(query, vec.Decode(c.Embedding))})
	}
	sort.Slice(scoredC, func(i, j int) bool { return scoredC[i].score > scoredC[j].score })

	if k > len(scoredC) {
		k = len(scoredC)
	}
	out := make([]store.Correction, k)
	for i := 0; i < k; i++ {
		out[i] = scoredC[i].c
	}
	return out
}

const promptTemplate = `You are a filing assistant for a personal document archive. A new document just arrived. Decide where it belongs, reusing the existing folder structure and naming convention whenever a good match exists, and only proposing a new folder when nothing fits.

New document:
- type: %s
- date: %s
- summary: %s

Examples of existing files already organized in this archive (path relative to archive root), most similar to this new document:
%s
%s

Respond with ONLY a JSON object (no markdown fences, no commentary):
{
  "suggested_dir": "folder path relative to the archive root, using the existing structure's conventions",
  "suggested_filename": "filename including extension, following the existing naming convention",
  "rationale": "one sentence explaining the choice",
  "confidence": 0.0 to 1.0
}`

// Suggest builds a grounded prompt from retrieved neighbors and past
// corrections, then asks the generation model for a destination.
// onProgress, if non-nil, is called with the number of tokens generated so
// far as the model call streams its response.
func Suggest(ctx context.Context, client *ollama.Client, model string, doc *extract.Document, docEmbedding []float32, neighbors []store.CatalogEntry, corrections []store.Correction, topKCorrections int, onProgress func(tokens int)) (*Suggestion, error) {
	var examples strings.Builder
	for _, n := range neighbors {
		fmt.Fprintf(&examples, "- %s\n", strings.TrimPrefix(n.Dir+"/"+n.Filename, "/"))
	}
	if examples.Len() == 0 {
		examples.WriteString("(archive is empty so far)\n")
	}

	similar := similarCorrections(corrections, docEmbedding, topKCorrections)
	var correctionBlock strings.Builder
	if len(similar) > 0 {
		correctionBlock.WriteString("\nPast corrections you should learn from (the user moved/renamed similar documents to these exact locations):\n")
		for _, c := range similar {
			fmt.Fprintf(&correctionBlock, "- %s/%s\n", strings.TrimPrefix(c.FinalDir, "/"), c.FinalFilename)
		}
	}

	prompt := fmt.Sprintf(promptTemplate, doc.DocType, doc.DocDate, doc.Summary, examples.String(), correctionBlock.String())

	resp, err := client.Generate(ctx, model, prompt, nil, true, onProgress)
	if err != nil {
		return nil, fmt.Errorf("suggestion model: %w", err)
	}

	cleaned := strings.TrimSpace(resp)
	cleaned = strings.TrimPrefix(cleaned, "```json")
	cleaned = strings.TrimPrefix(cleaned, "```")
	cleaned = strings.TrimSuffix(cleaned, "```")

	var s Suggestion
	if err := json.Unmarshal([]byte(strings.TrimSpace(cleaned)), &s); err != nil {
		return nil, fmt.Errorf("parse suggestion as JSON: %w (raw: %s)", err, resp)
	}
	return &s, nil
}
