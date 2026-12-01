// Package suggest proposes a destination folder and filename for a newly
// scanned document, grounded in the user's existing archive structure and
// past corrections, via retrieval over local embeddings.
package suggest

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"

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

// DateOption is one date the user can pick for the filename, with the
// complete filename that choice gives — assembled in the folder's naming
// style, so picking an option in the UI is just taking its Filename. An
// option with an empty Date is "no date in the filename".
type DateOption struct {
	Date        string  `json:"date"`
	Label       string  `json:"label,omitempty"`
	Probability float64 `json:"probability"`
	Filename    string  `json:"filename"`
}

// Prompt is one prompt sent to a language model and what came back, kept
// with the suggestion so the review UI can show exactly what the model was
// asked and how it answered — the material for improving the prompts.
type Prompt struct {
	Name  string `json:"name"`  // what the prompt is for, e.g. "Dates and summary"
	Model string `json:"model"` // the model it was sent to
	Text  string `json:"text"`  // the full prompt, as sent
	// Options are the request's other settings (format, temperature,
	// num_ctx, ...), by their Ollama names.
	Options map[string]any `json:"options,omitempty"`

	Response       string `json:"response,omitempty"` // the raw response text, as the model wrote it
	Thinking       string `json:"thinking,omitempty"` // hidden "thinking" output, if any
	Error          string `json:"error,omitempty"`    // why the call failed or its answer couldn't be used
	DoneReason     string `json:"doneReason,omitempty"`
	PromptTokens   int    `json:"promptTokens,omitempty"`
	ResponseTokens int    `json:"responseTokens,omitempty"`
	DurationMS     int64  `json:"durationMs,omitempty"`
}

// exchangePrompt keeps a model call: what was sent (prompt, as built here)
// and what came back; err, if set, is why the answer couldn't be used.
func exchangePrompt(name, model, prompt string, ex ollama.Exchange, err error) Prompt {
	p := Prompt{
		Name: name, Model: model, Text: prompt, Options: ex.Options,
		Response: ex.Response, Thinking: ex.Thinking, DoneReason: ex.DoneReason,
		PromptTokens: ex.PromptTokens, ResponseTokens: ex.ResponseTokens, DurationMS: ex.Duration.Milliseconds(),
	}
	if err != nil {
		p.Error = err.Error()
	}
	return p
}

// Analysis is what Analyze found out about a document.
type Analysis struct {
	Dates   []extract.DateCandidate
	Summary string
	Prompt  Prompt // set even when the model call fails
}

type Suggestion struct {
	Candidates        []DirCandidate `json:"candidates"`
	Neighbors         []NeighborInfo `json:"neighbors,omitempty"`
	DateOptions       []DateOption   `json:"date_options,omitempty"`
	SuggestedDir      string         `json:"suggested_dir"`
	SuggestedFilename string         `json:"suggested_filename"`
	Rationale         string         `json:"rationale"`
	Confidence        float64        `json:"confidence"`
	Prompt            Prompt         `json:"-"`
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

// maxDateCandidates caps how many dates are offered to the user.
const maxDateCandidates = 5

// The model is shown the first and the last few dates of the document: the
// letter date is usually among the first, a statement or signature date
// among the last, and everything in between is mostly noise (due dates,
// periods, references).
const (
	shownFirstDates = 5
	shownLastDates  = 3
)

// shownDates picks the dates the model gets to rate: the first
// shownFirstDates and the last shownLastDates of those found, in order of
// appearance, without repeating one when the two groups would overlap.
func shownDates(found []extract.FoundDate) []extract.FoundDate {
	if len(found) <= shownFirstDates+shownLastDates {
		return found
	}
	out := append([]extract.FoundDate{}, found[:shownFirstDates]...)
	return append(out, found[len(found)-shownLastDates:]...)
}

// analyzePromptTemplate asks the model for the two facts that are unreliable
// to derive from raw OCR text with regexes: which of the dates in the
// document is the one to file it under (an invoice mentions a due date, a
// birth date and a customer number before — or instead of — its own date,
// so there's often no single obvious answer) and a short summary. The dates
// were already extracted from the whole text by extract.FindDates, in many
// languages and notations, and are handed over with the text around them;
// the model's job is rating them, not finding them. The user makes the final
// pick.
const analyzePromptTemplate = `You are reading the OCR text of a scanned personal document (it may be in German, French, Italian, English or another language). Do two things.

1. "dates": rate which date this document should be filed under.
We have already extracted dates from the document with a date parser. %s Each date is shown as YYYY-MM-DD, followed by the text around it:
%s
Choose from these extracted dates only. Do not look for other dates in the OCR text below and do not make any up; if the list is empty, return an empty list. Rate every extracted date: give it a short "label" saying what it is (in the document's language, e.g. "Briefdatum", "Fälligkeit", "date of the letter") and a "probability" from 0 to 1 that it is the right one, and list them most likely first. The probabilities should add up to about 1.
- Decide by the text around each date: it tells you what kind of date it is. That text can be in any language, not only English (for example "fällig bis", "datée du", "scadenza", "vencimiento", "Bern, den"). Read it in the language it is written in.
- The number of occurrences says nothing about which date is right. A due date or the start of a period can appear many times, the letter date only once. Judge by the surrounding text.
- The right date is normally the date the document itself was issued or written (the letter date, often near the top next to a place name), or for a statement the date it is dated.
- A due date, deadline, validity period, birth date or the date of an event the document merely mentions is much less likely.
- Date ranges (a billing period such as "01.03.2025 - 31.03.2025", a validity or booking period) should probably be ignored. That does not mean the dates in a range can't be the right one: if such a date also appears elsewhere in the document on its own, outside the range, it can be.

2. "summary": one or two plain sentences saying what kind of document this is, who sent it and what it is about. Write in the document's language.

OCR text (may be cut off):
"""
%s
"""

Respond with ONLY a JSON object (no markdown fences, no commentary):
{"dates": [{"date": "YYYY-MM-DD", "label": "what this date is", "probability": 0.0}], "summary": "1-2 sentences"}`

// foundDatesSection renders the dates shown to the model, one per line with
// the text around the first occurrence and how often the date occurs, plus
// a sentence saying which dates of the document these are.
func foundDatesSection(shown []extract.FoundDate, total int) (intro, list string) {
	switch {
	case total == 0:
		return "No dates were found in the document.", "(none)\n"
	case total == len(shown):
		intro = fmt.Sprintf("These are all %d dates found in the whole document, in order of appearance.", total)
	default:
		intro = fmt.Sprintf("The document has %d dates in total; these are the first %d and the last %d of them, in order of appearance.", total, shownFirstDates, shownLastDates)
	}
	var sb strings.Builder
	for _, f := range shown {
		times := "once"
		if f.Count > 1 {
			times = fmt.Sprintf("%d times", f.Count)
		}
		fmt.Fprintf(&sb, "- %s (occurs %s): \"%s\"\n", f.Date, times, f.Context)
	}
	return intro, sb.String()
}

type analyzeResponse struct {
	Dates []struct {
		Date        string  `json:"date"`
		Label       string  `json:"label"`
		Probability float64 `json:"probability"`
	} `json:"dates"`
	Summary string `json:"summary"`
}

// Analyze rates the dates of a document and summarizes it.
//
// The dates come from the whole text (extract.FindDates); the first
// shownFirstDates and the last shownLastDates of them are shown to the model
// with their context, together with the first maxChars characters of the
// text, and the model rates them with a probability each. Only those dates
// are accepted back: one the model names that wasn't in the list is dropped,
// and a listed date it left out is kept with probability 0 (unknown) after
// the rated ones, so a model that skips or fails never loses a date that is
// plainly in the text. A date named twice keeps its higher probability and
// probabilities are clamped to 0-1. At most maxDateCandidates are returned.
//
// If the model call fails, the error is returned together with the shown
// dates unrated, so the caller can carry on with those.
func Analyze(ctx context.Context, client *ollama.Client, model, text string, maxChars int, onProgress func(tokens int, textSoFar string)) (Analysis, error) {
	found := extract.FindDates(text)
	shown := shownDates(found)
	unrated := make([]extract.DateCandidate, len(shown))
	shownSet := make(map[string]bool, len(shown))
	for i, f := range shown {
		unrated[i] = extract.DateCandidate{Date: f.Date}
		shownSet[f.Date] = true
	}
	capDates := func(d []extract.DateCandidate) []extract.DateCandidate {
		return d[:min(len(d), maxDateCandidates)]
	}

	intro, list := foundDatesSection(shown, len(found))
	prompt := fmt.Sprintf(analyzePromptTemplate, intro, list, truncateRunes(text, maxChars))
	const name = "Dates and summary"
	result := Analysis{Dates: capDates(unrated)}
	ex, err := client.Chat(ctx, model, prompt, nil, true, onProgress)
	if err != nil {
		err = fmt.Errorf("analysis model: %w", err)
		result.Prompt = exchangePrompt(name, model, prompt, ex, err)
		return result, err
	}
	resp := ex.Response
	var ar analyzeResponse
	if err := json.Unmarshal([]byte(cleanJSON(resp)), &ar); err != nil {
		result.Prompt = exchangePrompt(name, model, prompt, ex, fmt.Errorf("the response is not the JSON asked for: %w", err))
		return result, fmt.Errorf("parse analysis as JSON: %w (raw: %s)", err, resp)
	}
	result.Prompt = exchangePrompt(name, model, prompt, ex, nil)

	var dates []extract.DateCandidate
	index := map[string]int{}
	for _, d := range ar.Dates {
		date := strings.TrimSpace(d.Date)
		if !shownSet[date] {
			continue
		}
		prob := min(max(d.Probability, 0), 1)
		if i, seen := index[date]; seen {
			if prob > dates[i].Probability {
				dates[i].Probability = prob
			}
			continue
		}
		index[date] = len(dates)
		dates = append(dates, extract.DateCandidate{Date: date, Label: strings.TrimSpace(d.Label), Probability: prob})
	}
	sort.SliceStable(dates, func(i, j int) bool { return dates[i].Probability > dates[j].Probability })
	for _, u := range unrated {
		if _, seen := index[u.Date]; !seen {
			dates = append(dates, u)
		}
	}
	result.Dates, result.Summary = capDates(dates), strings.TrimSpace(ar.Summary)
	return result, nil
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

// filenamePromptTemplate asks only for the descriptive part of the
// filename. The date and extension are added in code, in the layout the
// folder's existing filenames use (see namingStyle), because the model
// can't be relied on to follow a date convention from instructions alone.
const filenamePromptTemplate = `You are naming a file for a personal document archive. A new document just arrived and will most likely be filed in the folder below. Propose only the descriptive part of its filename; the date and the file extension are added automatically afterwards.

Target folder: %s

Descriptive parts of the filenames already in that folder (most similar first):
%s
Most similar documents in the whole archive (path relative to the archive root, most similar first, with similarity from 0 to 1):
%s
New document (for understanding only; do NOT copy this text into the name):
- type: %s
- content: %s

How to decide:
1. Usually the new document is the same kind as an existing one (another payslip, another statement of the same account, another invoice from the same company). Then the answer is that existing descriptive part, copied character for character.
2. Only if no existing name fits, write a new one in the same style: same language, capitalization, word separator and similar length. Keep it short and generic.

The existing names are the pattern to follow. Most names are just the kind of document ("Lohnabrechnung", "Kontoauszug") with no month, year, person name or reference number. Add such a part only if the existing names of that kind have one too, in the same position and form. The content text often mentions months, years and names; that alone is no reason to put them in the name.

Example 1:
Existing names: Kontoauszug, Steuererklaerung
New document content: "Kontoauszug UBS Privatkonto März 2023 für Anna Muster"
Answer: {"same_kind_as": "Kontoauszug", "name": "Kontoauszug", "rationale": "Another account statement; the existing names carry no month or person, so neither does this one."}

Example 2:
Existing names: Lohnabrechnung_Anna, Lohnabrechnung_Marco
New document content: "Lohnabrechnung Juni 2021 für Marco Muster"
Answer: {"same_kind_as": "Lohnabrechnung_Marco", "name": "Lohnabrechnung_Marco", "rationale": "The existing payslips include the first name, so the same pattern is kept."}

Respond with ONLY a JSON object (no markdown fences, no commentary):
{
  "same_kind_as": "the existing descriptive part it matches, or \"\" if none",
  "name": "descriptive part only, without date and extension",
  "rationale": "one sentence explaining the name choice"
}`

type filenameResponse struct {
	// SameKindAs is asked before Name so the model commits to an existing
	// example (if any) before writing the name. Unused in code for now.
	SameKindAs string `json:"same_kind_as"`
	Name       string `json:"name"`
	Rationale  string `json:"rationale"`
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
func Suggest(ctx context.Context, client *ollama.Client, model string, doc *extract.Document, docEmbedding []float32, neighbors []store.CatalogEntry, corrections []store.Correction, topKCorrections, maxCandidates int, naming store.NamingPrefs, onProgress func(tokens int, textSoFar string)) (*Suggestion, error) {
	candidates := CandidateDirs(neighbors, docEmbedding, corrections, topKCorrections, maxCandidates)
	neighborInfos := NeighborInfos(neighbors, docEmbedding, 0)

	if len(candidates) == 0 {
		prompt := fmt.Sprintf(fallbackPromptTemplate, doc.DocType, doc.DocDate, doc.Summary)
		ex, err := client.Chat(ctx, model, prompt, nil, true, onProgress)
		if err != nil {
			return nil, fmt.Errorf("suggestion model: %w", err)
		}
		resp := ex.Response
		var s Suggestion
		if err := json.Unmarshal([]byte(cleanJSON(resp)), &s); err != nil {
			return nil, fmt.Errorf("parse suggestion as JSON: %w (raw: %s)", err, resp)
		}
		if s.SuggestedDir != "" {
			s.Candidates = []DirCandidate{{Dir: s.SuggestedDir}}
		}
		// Nothing in the archive to follow: the model's filename stands,
		// unless the user wants filenames always or never dated.
		if naming.Mode() != store.DateAuto {
			style := namingStyle{}.withPrefs(naming)
			s.DateOptions = style.dateOptions(s.SuggestedFilename, doc.Dates)
			s.SuggestedFilename = style.buildFilename(s.SuggestedFilename, "")
			if len(s.DateOptions) > 0 {
				s.SuggestedFilename = s.DateOptions[0].Filename
			}
		}
		s.Prompt = exchangePrompt("Folder and filename (archive is empty)", model, prompt, ex, nil)
		return &s, nil
	}

	top := candidates[0]
	var similar strings.Builder
	for _, n := range neighborInfos {
		fmt.Fprintf(&similar, "- %s (similarity %.2f)\n", n.Path, n.Score)
	}

	style := detectNamingStyle(styleExamples(top), neighborBasenames(neighborInfos)).withPrefs(naming)
	var bits strings.Builder
	for _, name := range style.NameBits {
		fmt.Fprintf(&bits, "- %s\n", name)
	}

	prompt := fmt.Sprintf(filenamePromptTemplate, orRoot(top.Dir), bits.String(), similar.String(), doc.DocType, doc.Summary)
	ex, err := client.Chat(ctx, model, prompt, nil, true, onProgress)
	if err != nil {
		return nil, fmt.Errorf("suggestion model: %w", err)
	}
	resp := ex.Response

	var fr filenameResponse
	if err := json.Unmarshal([]byte(cleanJSON(resp)), &fr); err != nil {
		return nil, fmt.Errorf("parse suggestion as JSON: %w (raw: %s)", err, resp)
	}

	// Filename for the most likely date; with no date in the folder's style
	// there are no options and this is just the name.
	dateOptions := style.dateOptions(fr.Name, doc.Dates)
	filename := style.buildFilename(fr.Name, "")
	if len(dateOptions) > 0 {
		filename = dateOptions[0].Filename
	}

	return &Suggestion{
		Candidates:        candidates,
		Neighbors:         neighborInfos,
		DateOptions:       dateOptions,
		SuggestedDir:      top.Dir,
		SuggestedFilename: filename,
		Prompt:            exchangePrompt("Filename", model, prompt, ex, nil),
		Rationale:         fr.Rationale,
		Confidence:        top.Score,
	}, nil
}

// styleReferenceCount is how many example filenames set the naming style.
const styleReferenceCount = 3

// styleExamples are the filenames in the top folder (what the user already
// filed there, including past corrections), which set the naming convention.
func styleExamples(top DirCandidate) []string {
	return top.ExampleFilenames[:min(styleReferenceCount, len(top.ExampleFilenames))]
}

// neighborBasenames are the filenames of all similar documents, most similar
// first, for when the top folder's own files don't show a date convention.
func neighborBasenames(neighbors []NeighborInfo) []string {
	out := make([]string, len(neighbors))
	for i, n := range neighbors {
		out[i] = path.Base(n.Path)
	}
	return out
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
