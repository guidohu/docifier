package suggest

import (
	"context"
	"strings"
	"testing"
	"time"

	"docifier/internal/extract"
	"docifier/internal/store"
)

func TestParseFilenameDate(t *testing.T) {
	tests := []struct {
		in       string
		want     datePattern
		wantName string
		ok       bool
	}{
		{"20250325_Umzugsservice.pdf", datePattern{"20060102", true, "_"}, "Umzugsservice", true},
		{"160901_Kontoauszug_Privatkonto.pdf", datePattern{"060102", true, "_"}, "Kontoauszug_Privatkonto", true},
		{"2016-09-01 Kontoauszug.pdf", datePattern{"2006-01-02", true, " "}, "Kontoauszug", true},
		{"Adressänderung_20250325.pdf", datePattern{"20060102", false, "_"}, "Adressänderung", true},
		{"Rechnung-01.09.2016.pdf", datePattern{"02.01.2006", false, "-"}, "Rechnung", true},
		{"Versicherung.pdf", datePattern{}, "Versicherung", false},
		// A number that isn't a calendar date is part of the name.
		{"20250325Umzug.pdf", datePattern{"20060102", true, ""}, "Umzug", true},
		{"2016_09_01_Kontoauszug.pdf", datePattern{"2006_01_02", true, "_"}, "Kontoauszug", true},
		{"2016-09_Kontoauszug.pdf", datePattern{"2006-01", true, "_"}, "Kontoauszug", true},
		{"Kontoauszug 01-09-2016.pdf", datePattern{"02-01-2006", false, " "}, "Kontoauszug", true},
		{"20250325.pdf", datePattern{"20060102", true, "_"}, "", true},
		{"99999999_x.pdf", datePattern{}, "99999999_x", false},
		// A longer number is not a date with something glued on.
		{"2025032512_x.pdf", datePattern{}, "2025032512_x", false},
		{"Rechnung_123456789.pdf", datePattern{}, "Rechnung_123456789", false},
	}
	for _, tt := range tests {
		got, name, ok := parseFilenameDate(tt.in)
		if ok != tt.ok || got != tt.want || name != tt.wantName {
			t.Errorf("parseFilenameDate(%q) = (%+v, %q, %v), want (%+v, %q, %v)", tt.in, got, name, ok, tt.want, tt.wantName, tt.ok)
		}
	}
}

func TestDetectNamingStyleMajorityWinsAndTiesGoToTheMostSimilar(t *testing.T) {
	st := detectNamingStyle([]string{"Name_20250101.pdf", "20240101_Other.pdf", "20230101_Third.pdf"}, nil)
	if !st.Date.Prefix || st.Date.Layout != "20060102" {
		t.Errorf("expected the majority prefix layout, got %+v", st.Date)
	}
	st = detectNamingStyle([]string{"160901_A.pdf", "20240101_B.pdf"}, nil)
	if st.Date.Layout != "060102" {
		t.Errorf("expected the most similar example to break the tie, got %+v", st.Date)
	}
	if st := detectNamingStyle([]string{"Alpha.pdf", "Beta.pdf"}, nil); st.HasDate {
		t.Errorf("no dates in the examples, got %+v", st)
	}
}

func TestBuildFilename(t *testing.T) {
	prefix := detectNamingStyle([]string{"20250325_Umzugsservice.pdf"}, nil)
	short := detectNamingStyle([]string{"160901_Kontoauszug_Privatkonto.pdf"}, nil)
	suffix := detectNamingStyle([]string{"Rechnung_2016-09-01.pdf"}, nil)
	none := detectNamingStyle([]string{"Versicherung.pdf"}, nil)

	tests := []struct {
		name  string
		st    namingStyle
		model string
		date  string
		want  string
	}{
		{"prefix", prefix, "Adressänderung", "2025-03-25", "20250325_Adressänderung.pdf"},
		{"two-digit year", short, "Kontoauszug_Privatkonto", "2016-09-30", "160930_Kontoauszug_Privatkonto.pdf"},
		{"suffix", suffix, "Rechnung", "2016-09-30", "Rechnung_2016-09-30.pdf"},
		{"folder has no dates", none, "Versicherung", "2016-09-30", "Versicherung.pdf"},
		{"unknown date is left out", prefix, "Adressänderung", "", "Adressänderung.pdf"},
		{"model repeats the date and extension", prefix, "20250325_Adressänderung.pdf", "2025-03-25", "20250325_Adressänderung.pdf"},
		{"model uses spaces and a path", prefix, "Post / Adress änderung", "2025-03-25", "20250325_Post_Adress_änderung.pdf"},
		{"empty model name", prefix, "  ", "2025-03-25", "20250325_Dokument.pdf"},
	}
	for _, tt := range tests {
		if got := tt.st.buildFilename(tt.model, tt.date); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

// The two reports that led to this: the model put the date at the end, and
// wrote a long name with an extra date, instead of following the folder.
func TestSuggestAssemblesTheFilenameInTheFolderStyle(t *testing.T) {
	tests := []struct {
		name      string
		neighbors []store.CatalogEntry
		model     string
		want      string
	}{
		{
			name: "date prefix YYYYMMDD",
			neighbors: []store.CatalogEntry{
				dirEntry("Cloud/_Alex/post", "20250325_Umzugsservice.pdf", []float32{1, 0}),
				dirEntry("Cloud/_Alex/post", "20140404_Post_Weiterleitung_Kündigung.pdf", []float32{0.9, 0.4}),
			},
			model: `{"name":"Adressänderung","rationale":"r"}`,
			want:  "20250325_Adressänderung.pdf",
		},
		{
			name: "top folder uses YYMMDD even though another folder uses YYYYMMDD",
			neighbors: []store.CatalogEntry{
				dirEntry("Cloud/_Alex/bank/hausbank", "160901_Kontoauszug_Privatkonto.pdf", []float32{1, 0}),
				dirEntry("Cloud/_Alex/post", "20161115_Post_Weiterleitung_Rechnung_Mahnung.pdf", []float32{0.6, 0.8}),
				dirEntry("Cloud/_Alex/post", "20140107_Post_Weiterleitung_Bestätigung.pdf", []float32{0.6, 0.8}),
			},
			model: `{"name":"Kontoauszug_Erika_Müller_20160901_30_09_2016","rationale":"r"}`,
			want:  "250325_Kontoauszug_Erika_Müller.pdf",
		},
	}
	for _, tt := range tests {
		var prompt string
		client := fakeModel(t, tt.model, &prompt)
		doc := &extract.Document{DocType: "letter", DocDate: "2025-03-25", Dates: []extract.DateCandidate{{Date: "2025-03-25"}}, Summary: "s"}
		sg, err := Suggest(context.Background(), client, "m", doc, []float32{1, 0}, tt.neighbors, nil, 3, 3, store.NamingPrefs{}, nil)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if sg.SuggestedFilename != tt.want {
			t.Errorf("%s: filename = %q, want %q\nprompt:\n%s", tt.name, sg.SuggestedFilename, tt.want, prompt)
		}
		// The model is shown descriptive parts only, never dates to copy.
		if strings.Contains(prompt, "2025-03-25") {
			t.Errorf("%s: the document date must not be in the prompt", tt.name)
		}
	}
}

func TestSuggestPromptListsDescriptivePartsOfTheTopFolder(t *testing.T) {
	var prompt string
	client := fakeModel(t, `{"name":"X","rationale":"r"}`, &prompt)
	neighbors := []store.CatalogEntry{
		dirEntry("bank", "160901_Kontoauszug_Privatkonto.pdf", []float32{1, 0}),
		dirEntry("post", "20161115_Post_Weiterleitung.pdf", []float32{0.6, 0.8}),
	}
	doc := &extract.Document{DocType: "letter", DocDate: "2016-09-30", Summary: "s"}
	if _, err := Suggest(context.Background(), client, "m", doc, []float32{1, 0}, neighbors, nil, 3, 3, store.NamingPrefs{}, nil); err != nil {
		t.Fatal(err)
	}
	section := prompt[strings.Index(prompt, "Descriptive parts"):strings.Index(prompt, "Most similar documents in the whole archive")]
	if !strings.Contains(section, "- Kontoauszug_Privatkonto\n") {
		t.Errorf("expected the top folder's descriptive part:\n%s", section)
	}
	if strings.Contains(section, "160901") || strings.Contains(section, "Post_Weiterleitung") {
		t.Errorf("dates and other folders' names must not be in the style section:\n%s", section)
	}
}

func TestSuggestOffersAFilenamePerDate(t *testing.T) {
	client := fakeModel(t, `{"name":"Adressänderung","rationale":"r"}`, nil)
	neighbors := []store.CatalogEntry{dirEntry("post", "20250325_Umzugsservice.pdf", []float32{1, 0})}
	doc := &extract.Document{
		DocType: "letter", DocDate: "2025-03-25", Summary: "s",
		Dates: []extract.DateCandidate{
			{Date: "2025-03-25", Label: "Briefdatum", Probability: 0.7},
			{Date: "2025-04-30", Label: "Fälligkeit", Probability: 0.3},
		},
	}
	sg, err := Suggest(context.Background(), client, "m", doc, []float32{1, 0}, neighbors, nil, 3, 3, store.NamingPrefs{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []DateOption{
		{Date: "2025-03-25", Label: "Briefdatum", Probability: 0.7, Filename: "20250325_Adressänderung.pdf"},
		{Date: "2025-04-30", Label: "Fälligkeit", Probability: 0.3, Filename: "20250430_Adressänderung.pdf"},
		{Label: "No date", Filename: "Adressänderung.pdf"},
	}
	if len(sg.DateOptions) != len(want) {
		t.Fatalf("got %+v", sg.DateOptions)
	}
	for i := range want {
		if sg.DateOptions[i] != want[i] {
			t.Errorf("option %d = %+v, want %+v", i, sg.DateOptions[i], want[i])
		}
	}
	if sg.SuggestedFilename != want[0].Filename {
		t.Errorf("the suggested filename should use the most likely date, got %q", sg.SuggestedFilename)
	}
}

// With a dated folder but no date in the document, the filename still gets
// the prefix: today's date, offered as such.
func TestSuggestWithoutAnyDateFallsBackToTodayWhenTheFolderIsDated(t *testing.T) {
	old := now
	now = func() time.Time { return time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { now = old })

	client := fakeModel(t, `{"name":"Adressänderung","rationale":"r"}`, nil)
	neighbors := []store.CatalogEntry{dirEntry("post", "20250325_Umzugsservice.pdf", []float32{1, 0})}
	doc := &extract.Document{DocType: "letter", Summary: "s"}
	sg, err := Suggest(context.Background(), client, "m", doc, []float32{1, 0}, neighbors, nil, 3, 3, store.NamingPrefs{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sg.SuggestedFilename != "20261008_Adressänderung.pdf" {
		t.Errorf("got %q", sg.SuggestedFilename)
	}
	if len(sg.DateOptions) != 2 || sg.DateOptions[0].Date != "2026-10-08" || sg.DateOptions[1].Date != "" {
		t.Errorf("expected today's date and no date, got %+v", sg.DateOptions)
	}
}

func TestSuggestWithoutAnyDateInAnUndatedFolderHasNoPrefix(t *testing.T) {
	client := fakeModel(t, `{"name":"Adressänderung","rationale":"r"}`, nil)
	neighbors := []store.CatalogEntry{dirEntry("post", "Umzugsservice.pdf", []float32{1, 0})}
	doc := &extract.Document{DocType: "letter", Summary: "s"}
	sg, err := Suggest(context.Background(), client, "m", doc, []float32{1, 0}, neighbors, nil, 3, 3, store.NamingPrefs{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sg.SuggestedFilename != "Adressänderung.pdf" || len(sg.DateOptions) != 0 {
		t.Errorf("got %q, options %+v", sg.SuggestedFilename, sg.DateOptions)
	}
}

func TestNoDateOptionsWhenTheFolderHasNoDateStyle(t *testing.T) {
	st := detectNamingStyle([]string{"Versicherung.pdf"}, nil)
	if got := st.dateOptions("X", []extract.DateCandidate{{Date: "2025-01-01"}}); got != nil {
		t.Errorf("every option would give the same filename, got %+v", got)
	}
}

func TestDetectNamingStyleFallsBackToOtherSimilarFiles(t *testing.T) {
	// The top folder's files are undated, but everything else similar is
	// prefixed: a new file should be, too.
	st := detectNamingStyle(
		[]string{"Versicherung.pdf", "Police.pdf"},
		[]string{"Versicherung.pdf", "20240101_A.pdf", "20230101_B.pdf", "Z.pdf"},
	)
	if !st.HasDate || !st.Date.Prefix || st.Date.Layout != "20060102" || st.Date.Sep != "_" {
		t.Errorf("expected the neighbors' YYYYMMDD_ prefix, got %+v", st)
	}
	if len(st.NameBits) != 2 || st.NameBits[0] != "Versicherung" {
		t.Errorf("the descriptive examples should still come from the top folder, got %v", st.NameBits)
	}
}

func TestDetectNamingStyleTopFolderBeatsOtherFolders(t *testing.T) {
	st := detectNamingStyle(
		[]string{"160901_Kontoauszug.pdf"},
		[]string{"160901_Kontoauszug.pdf", "20240101_A.pdf", "20230101_B.pdf"},
	)
	if st.Date.Layout != "060102" {
		t.Errorf("the top folder's own convention must win, got %+v", st.Date)
	}
}

func TestDetectNamingStyleOneDatedFileIsEnough(t *testing.T) {
	st := detectNamingStyle([]string{"Alpha.pdf", "20240101_B.pdf", "Gamma.pdf"}, nil)
	if !st.HasDate || !st.Date.Prefix {
		t.Errorf("a single dated example should set the convention, got %+v", st)
	}
}

func TestDetectNamingStyleSeparatorIsTheMostCommonOne(t *testing.T) {
	st := detectNamingStyle([]string{"20250101-A.pdf", "20240101_B.pdf", "20230101_C.pdf"}, nil)
	if st.Date.Sep != "_" {
		t.Errorf("got separator %q, want _", st.Date.Sep)
	}
}

func TestBuildFilenameFollowsAdjacentAndMonthOnlyStyles(t *testing.T) {
	adjacent := detectNamingStyle([]string{"20250325Umzug.pdf"}, nil)
	if got := adjacent.buildFilename("Adresse", "2025-04-30"); got != "20250430Adresse.pdf" {
		t.Errorf("got %q", got)
	}
	month := detectNamingStyle([]string{"2016-09_Kontoauszug.pdf"}, nil)
	if got := month.buildFilename("Kontoauszug", "2016-10-31"); got != "2016-10_Kontoauszug.pdf" {
		t.Errorf("got %q", got)
	}
}

// If the similar files are date-prefixed, so is the suggestion — even when
// the most probable folder itself has only undated examples.
func TestSuggestPrefixesTheDateWhenOnlyOtherSimilarFilesHaveOne(t *testing.T) {
	client := fakeModel(t, `{"name":"Adressänderung","rationale":"r"}`, nil)
	neighbors := []store.CatalogEntry{
		dirEntry("Cloud/misc", "Versicherung.pdf", []float32{1, 0}),
		dirEntry("Cloud/post", "20250325_Umzugsservice.pdf", []float32{0.9, 0.4}),
		dirEntry("Cloud/post", "20140404_Post_Weiterleitung.pdf", []float32{0.8, 0.6}),
	}
	doc := &extract.Document{DocType: "letter", DocDate: "2025-05-06", Dates: []extract.DateCandidate{{Date: "2025-05-06"}}, Summary: "s"}
	sg, err := Suggest(context.Background(), client, "m", doc, []float32{1, 0}, neighbors, nil, 3, 3, store.NamingPrefs{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sg.SuggestedDir != "Cloud/misc" || sg.SuggestedFilename != "20250506_Adressänderung.pdf" {
		t.Errorf("got %q in %q", sg.SuggestedFilename, sg.SuggestedDir)
	}
}
