package suggest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"docifier/internal/extract"
	"docifier/internal/ollama"
	"docifier/internal/store"
	"docifier/internal/vec"
)

func entry(path string, embedding []float32) store.CatalogEntry {
	return store.CatalogEntry{Path: path, Dir: "d", Filename: path, Embedding: vec.Encode(embedding)}
}

func TestNeighborsRanksBySimilarityAndRespectsK(t *testing.T) {
	entries := []store.CatalogEntry{
		entry("close.pdf", []float32{1, 1, 0}),
		entry("far.pdf", []float32{-1, -1, 0}),
		entry("medium.pdf", []float32{1, 0, 0}),
	}
	query := []float32{1, 0.9, 0}

	got := Neighbors(entries, query, 2)
	if len(got) != 2 {
		t.Fatalf("expected 2 neighbors, got %d", len(got))
	}
	if got[0].Path != "close.pdf" {
		t.Errorf("expected closest match first, got %q", got[0].Path)
	}
	if got[1].Path != "medium.pdf" {
		t.Errorf("expected second-closest match second, got %q", got[1].Path)
	}
}

func TestNeighborsSkipsEntriesWithoutEmbeddings(t *testing.T) {
	entries := []store.CatalogEntry{
		{Path: "no-embedding.pdf"},
		entry("has-embedding.pdf", []float32{1, 0}),
	}
	got := Neighbors(entries, []float32{1, 0}, 5)
	if len(got) != 1 || got[0].Path != "has-embedding.pdf" {
		t.Fatalf("expected only the entry with an embedding, got %+v", got)
	}
}

func TestNeighborsKLargerThanAvailable(t *testing.T) {
	entries := []store.CatalogEntry{entry("only.pdf", []float32{1, 0})}
	got := Neighbors(entries, []float32{1, 0}, 10)
	if len(got) != 1 {
		t.Fatalf("expected 1 neighbor, got %d", len(got))
	}
}

func dirEntry(dir, filename string, embedding []float32) store.CatalogEntry {
	return store.CatalogEntry{Dir: dir, Filename: filename, Embedding: vec.Encode(embedding)}
}

// TestCandidateDirsSurfacesBothSidesOfAnAmbiguousFiling guards the exact
// scenario retrieval-based suggestion exists to fix: a kind of document
// that's genuinely been filed under two different folders historically
// (e.g. "_Family" and "_Alex") must come back as two separate candidates,
// not collapsed into a single winner.
func TestCandidateDirsSurfacesBothSidesOfAnAmbiguousFiling(t *testing.T) {
	neighbors := []store.CatalogEntry{
		dirEntry("_Family", "2024-03-01_dentist.pdf", []float32{1, 1, 0}),
		dirEntry("_Alex", "2023-11-02_dentist.pdf", []float32{1, 0.95, 0}),
		dirEntry("_Family", "2022-07-10_dentist.pdf", []float32{1, 0.9, 0}),
	}
	query := []float32{1, 1, 0}

	got := CandidateDirs(neighbors, query, nil, 3, 3)
	if len(got) != 2 {
		t.Fatalf("expected 2 distinct candidate directories, got %d: %+v", len(got), got)
	}
	if got[0].Dir != "_Family" || got[0].Count != 2 {
		t.Errorf("expected _Family first with count 2, got %+v", got[0])
	}
	if got[1].Dir != "_Alex" || got[1].Count != 1 {
		t.Errorf("expected _Alex second with count 1, got %+v", got[1])
	}
}

func TestCandidateDirsCapsAtMaxCandidates(t *testing.T) {
	neighbors := []store.CatalogEntry{
		dirEntry("a", "x.pdf", []float32{1, 0}),
		dirEntry("b", "y.pdf", []float32{0.9, 0.1}),
		dirEntry("c", "z.pdf", []float32{0.8, 0.2}),
	}
	got := CandidateDirs(neighbors, []float32{1, 0}, nil, 3, 2)
	if len(got) != 2 {
		t.Fatalf("expected candidates capped at 2, got %d", len(got))
	}
	if got[0].Dir != "a" || got[1].Dir != "b" {
		t.Errorf("expected the two closest directories in order, got %+v", got)
	}
}

func TestCandidateDirsFoldsInSimilarCorrections(t *testing.T) {
	corrections := []store.Correction{
		{FinalDir: "_Family", FinalFilename: "2021-01-01_bill.pdf", Embedding: vec.Encode([]float32{1, 1, 0})},
	}
	got := CandidateDirs(nil, []float32{1, 1, 0}, corrections, 3, 3)
	if len(got) != 1 || got[0].Dir != "_Family" {
		t.Fatalf("expected a candidate from a past correction, got %+v", got)
	}
	if len(got[0].ExampleFilenames) != 1 || got[0].ExampleFilenames[0] != "2021-01-01_bill.pdf" {
		t.Errorf("expected the correction's filename as an example, got %+v", got[0].ExampleFilenames)
	}
}

func TestCandidateDirsEmptyWithNoNeighborsOrCorrections(t *testing.T) {
	got := CandidateDirs(nil, []float32{1, 0}, nil, 3, 3)
	if len(got) != 0 {
		t.Fatalf("expected no candidates for a cold-start archive, got %+v", got)
	}
}

func TestGuessDocTypeBorrowsFromClosestNeighbor(t *testing.T) {
	neighbors := []store.CatalogEntry{
		{Dir: "a", Filename: "x.pdf", DocType: "invoice", Embedding: vec.Encode([]float32{1, 0})},
		{Dir: "b", Filename: "y.pdf", DocType: "letter", Embedding: vec.Encode([]float32{0, 1})},
	}
	got := GuessDocType(neighbors, []float32{1, 0}, nil, 3)
	if got != "invoice" {
		t.Errorf("expected the closest neighbor's doc type, got %q", got)
	}
}

func TestGuessDocTypeSkipsNeighborsWithoutADocType(t *testing.T) {
	neighbors := []store.CatalogEntry{
		{Dir: "a", Filename: "x.pdf", DocType: "", Embedding: vec.Encode([]float32{1, 0})},
		{Dir: "b", Filename: "y.pdf", DocType: "letter", Embedding: vec.Encode([]float32{0.9, 0.1})},
	}
	got := GuessDocType(neighbors, []float32{1, 0}, nil, 3)
	if got != "letter" {
		t.Errorf("expected to skip the untyped closer neighbor and use the typed one, got %q", got)
	}
}

func TestGuessDocTypeReturnsEmptyWithNothingTyped(t *testing.T) {
	neighbors := []store.CatalogEntry{
		{Dir: "a", Filename: "x.pdf", Embedding: vec.Encode([]float32{1, 0})},
	}
	if got := GuessDocType(neighbors, []float32{1, 0}, nil, 3); got != "" {
		t.Errorf("expected empty doc type when nothing similar has one, got %q", got)
	}
}

func TestGuessDocTypePrefersAStrongerMatchingCorrection(t *testing.T) {
	neighbors := []store.CatalogEntry{
		{Dir: "a", Filename: "x.pdf", DocType: "letter", Embedding: vec.Encode([]float32{0.5, 0.5})},
	}
	corrections := []store.Correction{
		{FinalDir: "b", FinalFilename: "y.pdf", DocType: "invoice", Embedding: vec.Encode([]float32{1, 0})},
	}
	got := GuessDocType(neighbors, []float32{1, 0}, corrections, 3)
	if got != "invoice" {
		t.Errorf("expected the more similar correction's doc type to win, got %q", got)
	}
}

// fakeModel serves /api/chat with a fixed response and records the prompt it
// was sent.
func fakeModel(t *testing.T, response string, prompt *string) *ollama.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		if prompt != nil && len(req.Messages) > 0 {
			*prompt = req.Messages[0].Content
		}
		out, _ := json.Marshal(map[string]any{"message": map[string]string{"content": response}, "done": true})
		w.Write(out)
	}))
	t.Cleanup(srv.Close)
	return ollama.New(srv.URL)
}

func TestNeighborInfosUsesArchiveRelativePathsAndScores(t *testing.T) {
	neighbors := []store.CatalogEntry{
		dirEntry("_Family/Wohnen", "20250325_Umzugsservice.pdf", []float32{1, 0}),
		dirEntry("_Alex", "other.pdf", []float32{0, 1}),
	}
	got := NeighborInfos(neighbors, []float32{1, 0}, 1)
	if len(got) != 1 {
		t.Fatalf("expected the list capped at 1, got %+v", got)
	}
	if got[0].Path != "_Family/Wohnen/20250325_Umzugsservice.pdf" {
		t.Errorf("unexpected path %q", got[0].Path)
	}
	if got[0].Score < 0.99 {
		t.Errorf("expected ~1.0 similarity for an identical embedding, got %f", got[0].Score)
	}
}

const letterWithThreeDates = "Umzugsservice AG\nMusterstadt, 25. März 2025\nZahlbar bis 30.04.2025\nUmzug am 20.03.2025\n"

func TestAnalyzeReturnsRankedDatesAndSummary(t *testing.T) {
	var prompt string
	client := fakeModel(t, `{"dates":[
		{"date":"2025-04-30","label":"Fälligkeit","probability":0.1},
		{"date":"2025-03-25","label":"Briefdatum","probability":0.8},
		{"date":"2025-03-20","label":"Umzugstermin","probability":0.1}],
		"summary":"Bestätigung des Umzugs."}`, &prompt)

	res, err := Analyze(context.Background(), client, "m", letterWithThreeDates, 2000, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary != "Bestätigung des Umzugs." {
		t.Errorf("summary = %q", res.Summary)
	}
	dates := res.Dates
	if len(dates) != 3 || dates[0].Date != "2025-03-25" || dates[0].Label != "Briefdatum" || dates[0].Probability != 0.8 {
		t.Errorf("expected the most probable date first, got %+v", dates)
	}
	// Equal probabilities keep the model's order.
	if dates[1].Date != "2025-04-30" || dates[2].Date != "2025-03-20" {
		t.Errorf("unexpected order %+v", dates)
	}
	if !strings.Contains(prompt, "Umzugsservice AG") {
		t.Errorf("expected the OCR text in the prompt, got %q", prompt)
	}
}

// The model rates what the parser found; a date it names that isn't in the
// list (invented, or from a notation the parser doesn't know) is not taken.
func TestAnalyzeOnlyAcceptsDatesFromTheExtractedList(t *testing.T) {
	client := fakeModel(t, `{"dates":[
		{"date":"2024-01-01","label":"invented","probability":0.9},
		{"date":"25.03.2025","probability":0.9},
		{"date":"2025-13-45","probability":0.9},
		{"date":"","probability":0.9},
		{"date":"2025-03-25","label":" Briefdatum ","probability":1.7},
		{"date":"2025-03-25","label":"again","probability":0.2},
		{"date":"2025-04-30","probability":-3}],
		"summary":"s"}`, nil)
	res, err := Analyze(context.Background(), client, "m", letterWithThreeDates, 2000, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary != "s" {
		t.Errorf("expected summary kept, got %q", res.Summary)
	}
	got := res.Dates
	if len(got) != 3 {
		t.Fatalf("expected the three extracted dates, got %+v", got)
	}
	if got[0].Date != "2025-03-25" || got[0].Probability != 1 || got[0].Label != "Briefdatum" {
		t.Errorf("probability should be clamped and the first label kept: %+v", got[0])
	}
	if got[1].Date != "2025-04-30" || got[1].Probability != 0 {
		t.Errorf("negative probability should clamp to 0: %+v", got[1])
	}
	// Left out by the model: kept, unrated.
	if got[2].Date != "2025-03-20" || got[2].Probability != 0 {
		t.Errorf("expected the date the model skipped, unrated: %+v", got[2])
	}
}

func TestShownDatesAreTheFirstFiveAndLastThree(t *testing.T) {
	var found []extract.FoundDate
	for d := 1; d <= 12; d++ {
		found = append(found, extract.FoundDate{Date: fmt.Sprintf("2025-01-%02d", d)})
	}
	got := shownDates(found)
	var dates []string
	for _, f := range got {
		dates = append(dates, f.Date)
	}
	want := "2025-01-01 2025-01-02 2025-01-03 2025-01-04 2025-01-05 2025-01-10 2025-01-11 2025-01-12"
	if strings.Join(dates, " ") != want {
		t.Errorf("got %v, want %s", dates, want)
	}
	// Eight or fewer: all of them, once.
	if got := shownDates(found[:8]); len(got) != 8 {
		t.Errorf("got %d dates, want all 8", len(got))
	}
	if got := shownDates(found[:2]); len(got) != 2 {
		t.Errorf("got %d dates, want 2", len(got))
	}
}

func TestAnalyzeCapsTheNumberOfDates(t *testing.T) {
	var text, modelDates strings.Builder
	for d := 1; d <= 9; d++ {
		fmt.Fprintf(&text, "Datum %02d.01.2025\n", d)
		fmt.Fprintf(&modelDates, `{"date":"2025-01-%02d","probability":0.1},`, d)
	}
	client := fakeModel(t, `{"dates":[`+strings.TrimSuffix(modelDates.String(), ",")+`],"summary":"s"}`, nil)
	res, err := Analyze(context.Background(), client, "m", text.String(), 2000, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Dates) != maxDateCandidates {
		t.Errorf("got %d dates, want %d", len(res.Dates), maxDateCandidates)
	}
}

func TestAnalyzeWithNoDatesReturnsNone(t *testing.T) {
	var prompt string
	client := fakeModel(t, `{"dates":[{"date":"2025-03-25","probability":1}],"summary":"s"}`, &prompt)
	res, err := Analyze(context.Background(), client, "m", "no dates in here", 2000, nil)
	if err != nil || len(res.Dates) != 0 {
		t.Errorf("a date the model made up must not be taken, got (%+v, %v)", res.Dates, err)
	}
	if !strings.Contains(prompt, "No dates were found in the document.") {
		t.Errorf("the prompt should say there are no dates:\n%s", prompt)
	}
}

func TestAnalyzeOnlySendsTheStartOfTheText(t *testing.T) {
	var prompt string
	client := fakeModel(t, `{"dates":[],"summary":""}`, &prompt)

	text := strings.Repeat("a", 100) + "TAIL-MARKER"
	if _, err := Analyze(context.Background(), client, "m", text, 100, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompt, "TAIL-MARKER") {
		t.Error("text beyond maxChars must not be sent to the model")
	}
}

func TestAnalyzeInvalidJSONIsAnError(t *testing.T) {
	client := fakeModel(t, `not json`, nil)
	if _, err := Analyze(context.Background(), client, "m", "text", 100, nil); err == nil {
		t.Fatal("expected an error for a non-JSON response")
	}
}

// TestSuggestGivesTheModelSummaryFolderAndSimilarPaths guards the context
// the filename model gets: the summary, the most probable folder, and the
// full archive-relative paths of the similar documents with similarity.
func TestSuggestGivesTheModelSummaryFolderAndSimilarPaths(t *testing.T) {
	var prompt string
	client := fakeModel(t, `{"name":"Umzugsservice","rationale":"r"}`, &prompt)

	neighbors := []store.CatalogEntry{
		dirEntry("_Family", "20250325_Umzugsservice.pdf", []float32{1, 0}),
		dirEntry("_Alex", "20240101_Versicherung.pdf", []float32{0.5, 1}),
	}
	doc := &extract.Document{DocType: "letter", DocDate: "2025-03-25", Dates: []extract.DateCandidate{{Date: "2025-03-25"}}, Summary: "Umzug bestätigt."}

	sg, err := Suggest(context.Background(), client, "m", doc, []float32{1, 0}, neighbors, nil, 3, 3, store.NamingPrefs{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Umzug bestätigt.",
		"Target folder: _Family",
		"- _Family/20250325_Umzugsservice.pdf (similarity 1.00)",
		"- _Alex/20240101_Versicherung.pdf",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt is missing %q:\n%s", want, prompt)
		}
	}
	if sg.SuggestedFilename != "20250325_Umzugsservice.pdf" || sg.SuggestedDir != "_Family" {
		t.Errorf("unexpected suggestion %+v", sg)
	}
	if len(sg.Neighbors) != 2 {
		t.Errorf("expected both neighbors returned for the UI, got %+v", sg.Neighbors)
	}
}

// The reported case: a letter dated "25. März 2025" that the model, shown
// only the start of the text, said nothing about.
func TestAnalyzeKeepsDatesFoundInTheTextThatTheModelDidNotRate(t *testing.T) {
	var prompt string
	client := fakeModel(t, `{"dates":[{"date":"2025-03-25","label":"Briefdatum","probability":0.9}],"summary":"s"}`, &prompt)

	text := "Musterstadt, 25. März 2025\nBetreff: Adressänderung\n" + strings.Repeat("x ", 3000) + "\nAntwort bis 28. April 2025"
	res, err := Analyze(context.Background(), client, "m", text, 200, nil)
	if err != nil {
		t.Fatal(err)
	}
	dates := res.Dates
	if len(dates) != 2 || dates[0].Date != "2025-03-25" || dates[0].Probability != 0.9 ||
		dates[1].Date != "2025-04-28" || dates[1].Probability != 0 {
		t.Errorf("expected the rated date, then the unrated one found beyond the prompt text, got %+v", dates)
	}
	// The model is shown what the parser found, with context, even from
	// beyond the part of the text it is given.
	for _, want := range []string{`- 2025-03-25 (occurs once): "Musterstadt, 25. März 2025`, `- 2025-04-28 (occurs once): "`, "Antwort bis 28. April 2025"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt is missing %q:\n%s", want, prompt)
		}
	}
}

// What the prompt has to tell the model.
func TestAnalyzePromptExplainsTheExtractedDatesAndRanges(t *testing.T) {
	var prompt string
	client := fakeModel(t, `{"dates":[],"summary":"s"}`, &prompt)

	var text strings.Builder
	for d := 1; d <= 12; d++ {
		fmt.Fprintf(&text, "Eintrag %02d.01.2025\n", d)
	}
	text.WriteString("Zeitraum 01.01.2025 - 31.01.2025\n")
	if _, err := Analyze(context.Background(), client, "m", text.String(), 5000, nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"already extracted dates from the document",
		"the first 5 and the last 3",
		"The document has 13 dates in total",
		"Choose from these extracted dates only",
		"do not make any up",
		"Decide by the text around each date",
		"That text can be in any language, not only English",
		"The number of occurrences says nothing about which date is right",
		"Date ranges",
		"should probably be ignored",
		"does not mean the dates in a range can't be the right one",
		"also appears elsewhere in the document on its own",
		"- 2025-01-01 (occurs 2 times)", // in the list and as the start of the range
		"- 2025-01-12 (occurs once)",
		"- 2025-01-31 (occurs once)", // the end of the range is the last date
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt is missing %q:\n%s", want, prompt)
		}
	}
	// 5 first + 3 last: the dates in between are not shown.
	for _, hidden := range []string{"- 2025-01-06 ", "- 2025-01-09 "} {
		if strings.Contains(prompt, hidden) {
			t.Errorf("prompt should not list %q", hidden)
		}
	}
}

func TestAnalyzeWithFewDatesSaysAllWereShown(t *testing.T) {
	var prompt string
	client := fakeModel(t, `{"dates":[],"summary":"s"}`, &prompt)
	if _, err := Analyze(context.Background(), client, "m", letterWithThreeDates, 2000, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "These are all 3 dates found in the whole document") {
		t.Errorf("prompt:\n%s", prompt)
	}
}

func TestAnalyzeStillReturnsFoundDatesWhenTheModelFails(t *testing.T) {
	for name, response := range map[string]string{"not json": `nonsense`} {
		client := fakeModel(t, response, nil)
		res, err := Analyze(context.Background(), client, "m", "Musterstadt, 25. März 2025", 2000, nil)
		dates, summary := res.Dates, res.Summary
		if err == nil {
			t.Errorf("%s: expected an error", name)
		}
		if len(dates) != 1 || dates[0].Date != "2025-03-25" || summary != "" {
			t.Errorf("%s: got (%+v, %q)", name, dates, summary)
		}
	}

	down := ollama.New("http://127.0.0.1:1")
	res, err := Analyze(context.Background(), down, "m", "Musterstadt, 25. März 2025", 2000, nil)
	dates := res.Dates
	if err == nil || len(dates) != 1 {
		t.Errorf("unreachable model: got (%+v, %v)", dates, err)
	}
}

// The review UI shows exactly what each model was asked, so the prompt kept
// with the result must be the text that was actually sent.
func TestAnalyzeAndSuggestKeepTheExactPromptSent(t *testing.T) {
	var sent string
	client := fakeModel(t, `{"dates":[],"summary":"s"}`, &sent)
	res, err := Analyze(context.Background(), client, "vision-1", "Musterstadt, 25. März 2025", 2000, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Prompt.Text != sent || res.Prompt.Model != "vision-1" || res.Prompt.Name == "" {
		t.Errorf("analysis prompt %+v does not match what was sent:\n%s", res.Prompt, sent)
	}
	if res.Prompt.Response != `{"dates":[],"summary":"s"}` || res.Prompt.Error != "" || res.Prompt.Options["format"] != "json" {
		t.Errorf("analysis exchange: response %q, error %q, options %v", res.Prompt.Response, res.Prompt.Error, res.Prompt.Options)
	}

	client = fakeModel(t, `{"name":"X","rationale":"r"}`, &sent)
	neighbors := []store.CatalogEntry{dirEntry("post", "20250325_A.pdf", []float32{1, 0})}
	sg, err := Suggest(context.Background(), client, "vision-1", &extract.Document{Summary: "s"}, []float32{1, 0}, neighbors, nil, 3, 3, store.NamingPrefs{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sg.Prompt.Text != sent || sg.Prompt.Model != "vision-1" || sg.Prompt.Name != "Filename" {
		t.Errorf("suggestion prompt %+v does not match what was sent:\n%s", sg.Prompt, sent)
	}
	if sg.Prompt.Response != `{"name":"X","rationale":"r"}` {
		t.Errorf("suggestion response = %q", sg.Prompt.Response)
	}

	client = fakeModel(t, `{"suggested_dir":"Inbox","suggested_filename":"a.pdf"}`, &sent)
	sg, err = Suggest(context.Background(), client, "vision-1", &extract.Document{Summary: "s"}, []float32{1, 0}, nil, nil, 3, 3, store.NamingPrefs{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sg.Prompt.Text != sent || sg.Prompt.Text == "" || sg.Prompt.Response == "" {
		t.Errorf("fallback prompt %+v does not match what was sent", sg.Prompt)
	}
}

// A response that isn't the JSON asked for is exactly what one wants to see
// when improving a prompt, so it is kept along with what was wrong with it.
func TestAnalyzeKeepsAnUnusableResponse(t *testing.T) {
	client := fakeModel(t, `Sure! Here are the dates: none.`, nil)
	res, err := Analyze(context.Background(), client, "m", "Musterstadt, 25. März 2025", 2000, nil)
	if err == nil {
		t.Fatal("expected an error for a response that isn't JSON")
	}
	if res.Prompt.Response != `Sure! Here are the dates: none.` || res.Prompt.Error == "" || res.Prompt.Text == "" {
		t.Errorf("prompt = %+v", res.Prompt)
	}
}

func TestAnalyzeKeepsThePromptEvenWhenTheModelFails(t *testing.T) {
	down := ollama.New("http://127.0.0.1:1")
	res, err := Analyze(context.Background(), down, "m", "Musterstadt, 25. März 2025", 2000, nil)
	if err == nil || res.Prompt.Text == "" || res.Prompt.Error == "" {
		t.Errorf("expected an error and the prompt, got (%+v, %v)", res.Prompt, err)
	}
}
