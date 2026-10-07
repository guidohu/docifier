// Package suggest proposes a destination folder and filename for a newly
// scanned document, grounded in the user's existing archive structure and
// past corrections, via retrieval over local embeddings.
package suggest

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"docifier/internal/extract"
	"docifier/internal/ollama"
	"docifier/internal/store"
	"docifier/internal/vec"
)

// DirCandidate is one directory proposed as a destination for a new
// document, grounded in actual similar documents already filed there —
// never invented. When similar documents split across more than one
// directory (e.g. the same kind of document has historically been filed
// under two different people's folders), each shows up as its own
// candidate instead of the system silently picking one.
type DirCandidate struct {
	Dir              string   `json:"dir"`
	Score            float64  `json:"score"`
	Count            int      `json:"count"`
	ExampleFilenames []string `json:"exampleFilenames,omitempty"`
}

// NeighborInfo is one similar, already-archived document that grounded a
// suggestion, shown in the review UI and given to the filename model.
// Path is relative to the archive root (folder + filename).
type NeighborInfo struct {
	Path  string  `json:"path"`
	Score float64 `json:"score"`
}

type Suggestion struct {
	Candidates        []DirCandidate `json:"candidates"`
	Neighbors         []NeighborInfo `json:"neighbors,omitempty"`
	SuggestedDir      string         `json:"suggested_dir"`
	SuggestedFilename string         `json:"suggested_filename"`
	Rationale         string         `json:"rationale"`
	Confidence        float64        `json:"confidence"`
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

// NeighborInfos describes up to n of the given neighbors (already ranked by
// Neighbors) with their similarity to docEmbedding.
func NeighborInfos(neighbors []store.CatalogEntry, docEmbedding []float32, n int) []NeighborInfo {
	out := make([]NeighborInfo, 0, len(neighbors))
	for _, nb := range neighbors {
		if len(nb.Embedding) == 0 {
			continue
		}
		out = append(out, NeighborInfo{
			Path:  path.Join(nb.Dir, nb.Filename),
			Score: vec.Cosine(docEmbedding, vec.Decode(nb.Embedding)),
		})
	}
	if n > 0 && n < len(out) {
		out = out[:n]
	}
	return out
}

type scoredCorrection struct {
	c     store.Correction
	score float64
}

func topCorrections(all []store.Correction, query []float32, k int) []scoredCorrection {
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
	return scoredC[:k]
}

// GuessDocType returns the document type of whichever already-known
// document — an archived neighbor or a past correction — is most similar
// to the new one. There's no LLM classification step to ask directly
// anymore, so this is the stand-in: borrow the type from the closest
// match that actually has one recorded. Returns "" if nothing similar has
// a doc type yet (e.g. a fresh archive with no accepted documents so far).
func GuessDocType(neighbors []store.CatalogEntry, docEmbedding []float32, corrections []store.Correction, topKCorrections int) string {
	bestScore := -1.0
	bestType := ""

	consider := func(docType string, score float64) {
		if docType == "" || score <= bestScore {
			return
		}
		bestScore = score
		bestType = docType
	}

	for _, n := range neighbors {
		if len(n.Embedding) == 0 {
			continue
		}
		consider(n.DocType, vec.Cosine(docEmbedding, vec.Decode(n.Embedding)))
	}
	for _, sc := range topCorrections(corrections, docEmbedding, topKCorrections) {
		consider(sc.c.DocType, sc.score)
	}

	return bestType
}

// maxExampleFilenames caps how many existing filenames are kept per
// candidate directory, for display and as few-shot style examples when
// generating the new filename — a handful is enough to show the naming
// convention without bloating the prompt.
const maxExampleFilenames = 3

// CandidateDirs groups the retrieved neighbors and similar past corrections
// by directory, so the most probable destinations can be shown to the user
// as real, grounded options — never an LLM-invented path. When similar
// documents split across more than one directory (e.g. the same kind of
// document has historically been filed under two different people's
// folders), each directory shows up as its own candidate with its own
// score, instead of the system silently picking one side.
func CandidateDirs(neighbors []store.CatalogEntry, docEmbedding []float32, corrections []store.Correction, topKCorrections, maxCandidates int) []DirCandidate {
	byDir := make(map[string]*DirCandidate)
	order := make([]string, 0)

	add := func(dir, filename string, score float64) {
		c, ok := byDir[dir]
		if !ok {
			c = &DirCandidate{Dir: dir}
			byDir[dir] = c
			order = append(order, dir)
		}
		c.Count++
		if score > c.Score {
			c.Score = score
		}
		if filename != "" && len(c.ExampleFilenames) < maxExampleFilenames {
			c.ExampleFilenames = append(c.ExampleFilenames, filename)
		}
	}

	for _, n := range neighbors {
		if len(n.Embedding) == 0 {
			continue
		}
		add(n.Dir, n.Filename, vec.Cosine(docEmbedding, vec.Decode(n.Embedding)))
	}
	for _, sc := range topCorrections(corrections, docEmbedding, topKCorrections) {
		add(sc.c.FinalDir, sc.c.FinalFilename, sc.score)
	}

	out := make([]DirCandidate, 0, len(order))
	for _, dir := range order {
		out = append(out, *byDir[dir])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })

	if maxCandidates > 0 && maxCandidates < len(out) {
		out = out[:maxCandidates]
	}
	return out
}

// analyzePromptTemplate asks the model for the two facts that are unreliable
// to derive from raw OCR text with regexes: the date the document itself
// was issued (an invoice can mention a due date, a birth date and a
// customer number before its own date) and a short summary.
const analyzePromptTemplate = `You are reading the OCR text of a scanned personal document (it may be German). Extract two things.

- "date": the date this document itself was issued or written, as YYYY-MM-DD. Not a due date, deadline, validity period, birth date or the date of an event it merely mentions. Use "" if you can't tell.
- "summary": one or two plain sentences saying what kind of document this is, who sent it and what it is about. Write in the document's language.

OCR text (may be cut off):
"""
%s
"""

Respond with ONLY a JSON object (no markdown fences, no commentary):
{"date": "YYYY-MM-DD or empty", "summary": "1-2 sentences"}`

type analyzeResponse struct {
	Date    string `json:"date"`
	Summary string `json:"summary"`
}

var isoDateOnly = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// Analyze asks the model for the document's own date and a 1-2 sentence
// summary, from the first maxChars characters of its text. Either field
// may come back empty (the model wasn't sure); a date that isn't a real
// calendar date is dropped rather than trusted.
func Analyze(ctx context.Context, client *ollama.Client, model, text string, maxChars int, onProgress func(tokens int, textSoFar string)) (date, summary string, err error) {
	prompt := fmt.Sprintf(analyzePromptTemplate, truncateRunes(text, maxChars))
	resp, err := client.Generate(ctx, model, prompt, nil, true, onProgress)
	if err != nil {
		return "", "", fmt.Errorf("analysis model: %w", err)
	}
	var ar analyzeResponse
	if err := json.Unmarshal([]byte(cleanJSON(resp)), &ar); err != nil {
		return "", "", fmt.Errorf("parse analysis as JSON: %w (raw: %s)", err, resp)
	}

	date = strings.TrimSpace(ar.Date)
	if !isoDateOnly.MatchString(date) {
		date = ""
	} else if _, perr := time.Parse("2006-01-02", date); perr != nil {
		date = ""
	}
	return date, strings.TrimSpace(ar.Summary), nil
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// fallbackPromptTemplate asks the model to propose both a folder and a
// filename from scratch. It's only used when retrieval has nothing to
// ground a suggestion on at all (an empty or not-yet-indexed archive) —
// once any candidate directories exist, filenamePromptTemplate takes over
// and the folder choice is left entirely to the user.
const fallbackPromptTemplate = `You are a filing assistant for a personal document archive. A new document just arrived, and the archive is empty or not yet indexed, so there's no existing structure to match against. Propose a sensible folder and filename.

New document:
- type: %s
- date: %s
- summary: %s

Respond with ONLY a JSON object (no markdown fences, no commentary):
{
  "suggested_dir": "folder path relative to the archive root",
  "suggested_filename": "filename including extension",
  "rationale": "one sentence explaining the choice",
  "confidence": 0.0 to 1.0
}`

const filenamePromptTemplate = `You are a filing assistant for a personal document archive. A new document just arrived and will most likely be filed in the folder below. Propose its filename.

New document:
- type: %s
- date it was issued: %s
- summary: %s

Most probable folder: %s

Similar documents already in the archive (path relative to the archive root, most similar first, with similarity from 0 to 1):
%s
Rules:
- Follow the naming convention of the similar documents, in particular the folders' own pattern (e.g. a leading YYYYMMDD date followed by a short descriptive name).
- Use the document's issue date above as the date; never any other date.
- Keep the descriptive part short and generic. Do NOT add reference, customer, account or invoice numbers, and no extra dates.
- If a similar document is nearly identical (similarity above 0.98), reuse its descriptive name.
- Keep the .pdf extension.

Respond with ONLY a JSON object (no markdown fences, no commentary):
{
  "suggested_filename": "filename including extension",
  "rationale": "one sentence explaining the filename choice"
}`

type filenameResponse struct {
	SuggestedFilename string `json:"suggested_filename"`
	Rationale         string `json:"rationale"`
}

// Suggest proposes a destination for a new document. When retrieval found
// at least one candidate directory (grounded in actual similar documents),
// it trusts that retrieval entirely for the folder choice — candidates are
// returned as-is, never collapsed into one by the model — and only asks
// the generation model to name the file, given the document's summary and
// date, the most probable folder, and the paths of the most similar
// archived documents. With no candidates at all (cold-start archive), it
// falls back to asking the model to propose both. onProgress, if non-nil,
// is called with the number of tokens generated so far, plus the response
// text accumulated up to that point, as the model call streams its
// response.
func Suggest(ctx context.Context, client *ollama.Client, model string, doc *extract.Document, docEmbedding []float32, neighbors []store.CatalogEntry, corrections []store.Correction, topKCorrections, maxCandidates int, onProgress func(tokens int, textSoFar string)) (*Suggestion, error) {
	candidates := CandidateDirs(neighbors, docEmbedding, corrections, topKCorrections, maxCandidates)
	neighborInfos := NeighborInfos(neighbors, docEmbedding, 0)

	if len(candidates) == 0 {
		prompt := fmt.Sprintf(fallbackPromptTemplate, doc.DocType, doc.DocDate, doc.Summary)
		resp, err := client.Generate(ctx, model, prompt, nil, true, onProgress)
		if err != nil {
			return nil, fmt.Errorf("suggestion model: %w", err)
		}
		var s Suggestion
		if err := json.Unmarshal([]byte(cleanJSON(resp)), &s); err != nil {
			return nil, fmt.Errorf("parse suggestion as JSON: %w (raw: %s)", err, resp)
		}
		if s.SuggestedDir != "" {
			s.Candidates = []DirCandidate{{Dir: s.SuggestedDir}}
		}
		return &s, nil
	}

	top := candidates[0]
	var similar strings.Builder
	for _, n := range neighborInfos {
		fmt.Fprintf(&similar, "- %s (similarity %.2f)\n", n.Path, n.Score)
	}

	prompt := fmt.Sprintf(filenamePromptTemplate, doc.DocType, orUnknown(doc.DocDate), doc.Summary, orRoot(top.Dir), similar.String())
	resp, err := client.Generate(ctx, model, prompt, nil, true, onProgress)
	if err != nil {
		return nil, fmt.Errorf("suggestion model: %w", err)
	}

	var fr filenameResponse
	if err := json.Unmarshal([]byte(cleanJSON(resp)), &fr); err != nil {
		return nil, fmt.Errorf("parse suggestion as JSON: %w (raw: %s)", err, resp)
	}

	return &Suggestion{
		Candidates:        candidates,
		Neighbors:         neighborInfos,
		SuggestedDir:      top.Dir,
		SuggestedFilename: fr.SuggestedFilename,
		Rationale:         fr.Rationale,
		Confidence:        top.Score,
	}, nil
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

func orRoot(dir string) string {
	if dir == "" || dir == "." {
		return "(archive root)"
	}
	return dir
}

func cleanJSON(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}
