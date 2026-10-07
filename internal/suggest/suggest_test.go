package suggest

import (
	"context"
	"encoding/json"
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
// (e.g. "_Family" and "_Guido") must come back as two separate candidates,
// not collapsed into a single winner.
func TestCandidateDirsSurfacesBothSidesOfAnAmbiguousFiling(t *testing.T) {
	neighbors := []store.CatalogEntry{
		dirEntry("_Family", "2024-03-01_dentist.pdf", []float32{1, 1, 0}),
		dirEntry("_Guido", "2023-11-02_dentist.pdf", []float32{1, 0.95, 0}),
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
	if got[1].Dir != "_Guido" || got[1].Count != 1 {
		t.Errorf("expected _Guido second with count 1, got %+v", got[1])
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
		dirEntry("_Guido", "other.pdf", []float32{0, 1}),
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

func TestAnalyzeReturnsDateAndSummary(t *testing.T) {
	var prompt string
	client := fakeModel(t, `{"date":"2025-03-25","summary":"Bestätigung des Umzugs."}`, &prompt)

	date, summary, err := Analyze(context.Background(), client, "m", "Umzugsservice AG\nDatum: 25.03.2025", 2000, nil)
	if err != nil {
		t.Fatal(err)
	}
	if date != "2025-03-25" || summary != "Bestätigung des Umzugs." {
		t.Errorf("unexpected result: %q / %q", date, summary)
	}
	if !strings.Contains(prompt, "Umzugsservice AG") {
		t.Errorf("expected the OCR text in the prompt, got %q", prompt)
	}
}

func TestAnalyzeDropsInvalidDates(t *testing.T) {
	for _, bad := range []string{"25.03.2025", "2025-13-45", "sometime in March", ""} {
		client := fakeModel(t, `{"date":"`+bad+`","summary":"s"}`, nil)
		date, summary, err := Analyze(context.Background(), client, "m", "text", 2000, nil)
		if err != nil {
			t.Fatalf("%q: %v", bad, err)
		}
		if date != "" {
			t.Errorf("expected %q to be dropped, got %q", bad, date)
		}
		if summary != "s" {
			t.Errorf("expected summary kept, got %q", summary)
		}
	}
}

func TestAnalyzeOnlySendsTheStartOfTheText(t *testing.T) {
	var prompt string
	client := fakeModel(t, `{"date":"","summary":""}`, &prompt)

	text := strings.Repeat("a", 100) + "TAIL-MARKER"
	if _, _, err := Analyze(context.Background(), client, "m", text, 100, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompt, "TAIL-MARKER") {
		t.Error("text beyond maxChars must not be sent to the model")
	}
}

func TestAnalyzeInvalidJSONIsAnError(t *testing.T) {
	client := fakeModel(t, `not json`, nil)
	if _, _, err := Analyze(context.Background(), client, "m", "text", 100, nil); err == nil {
		t.Fatal("expected an error for a non-JSON response")
	}
}

// TestSuggestGivesTheModelSummaryFolderAndSimilarPaths guards the context
// the filename model gets: the summary, the most probable folder, and the
// full archive-relative paths of the similar documents with similarity.
func TestSuggestGivesTheModelSummaryFolderAndSimilarPaths(t *testing.T) {
	var prompt string
	client := fakeModel(t, `{"suggested_filename":"20250325_Umzugsservice.pdf","rationale":"r"}`, &prompt)

	neighbors := []store.CatalogEntry{
		dirEntry("_Family", "20250325_Umzugsservice.pdf", []float32{1, 0}),
		dirEntry("_Guido", "20240101_Versicherung.pdf", []float32{0.5, 1}),
	}
	doc := &extract.Document{DocType: "letter", DocDate: "2025-03-25", Summary: "Umzug bestätigt."}

	sg, err := Suggest(context.Background(), client, "m", doc, []float32{1, 0}, neighbors, nil, 3, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Umzug bestätigt.",
		"2025-03-25",
		"Most probable folder: _Family",
		"- _Family/20250325_Umzugsservice.pdf (similarity 1.00)",
		"- _Guido/20240101_Versicherung.pdf",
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
