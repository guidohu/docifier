package suggest

import (
	"context"
	"testing"

	"docifier/internal/extract"
	"docifier/internal/store"
)

func TestNamingPrefsDecideTheDateInTheFilename(t *testing.T) {
	dated := []store.CatalogEntry{
		dirEntry("post", "160901_Umzug.pdf", []float32{1, 0}),
		dirEntry("post", "170102_Rechnung.pdf", []float32{0.9, 0.4}),
	}
	datedAtEnd := []store.CatalogEntry{dirEntry("post", "Umzug-2016-09-01.pdf", []float32{1, 0})}
	undated := []store.CatalogEntry{
		dirEntry("post", "Umzug.pdf", []float32{1, 0}),
		dirEntry("post", "Rechnung.pdf", []float32{0.9, 0.4}),
	}
	tests := []struct {
		name      string
		prefs     store.NamingPrefs
		neighbors []store.CatalogEntry
		want      string
	}{
		{"auto follows a dated folder", store.NamingPrefs{}, dated, "250325_Brief.pdf"},
		{"auto leaves an undated folder undated", store.NamingPrefs{DateMode: store.DateAuto}, undated, "Brief_20240101.pdf"},
		{"auto with a format re-spells the folder's date", store.NamingPrefs{DateMode: store.DateAuto, DateFormat: "YYYY-MM-DD"}, dated, "2025-03-25_Brief.pdf"},
		{"auto with a format still leaves an undated folder alone", store.NamingPrefs{DateMode: store.DateAuto, DateFormat: "YYYY-MM-DD"}, undated, "Brief_20240101.pdf"},
		{"always dates an undated folder", store.NamingPrefs{DateMode: store.DateAlways, DateFormat: "YYYYMMDD"}, undated, "20250325_Brief.pdf"},
		{"always in the folder's format falls back to ISO", store.NamingPrefs{DateMode: store.DateAlways}, undated, "2025-03-25_Brief.pdf"},
		{"always in the folder's format keeps it", store.NamingPrefs{DateMode: store.DateAlways}, datedAtEnd, "Brief-2025-03-25.pdf"},
		{"a chosen format puts the date first", store.NamingPrefs{DateMode: store.DateAlways, DateFormat: "DD.MM.YYYY"}, datedAtEnd, "25.03.2025_Brief.pdf"},
		{"never drops the folder's date and the model's", store.NamingPrefs{DateMode: store.DateNever}, dated, "Brief.pdf"},
	}
	for _, tt := range tests {
		client := fakeModel(t, `{"name":"Brief_20240101","rationale":"r"}`, nil)
		doc := &extract.Document{DocType: "letter", DocDate: "2025-03-25", Dates: []extract.DateCandidate{{Date: "2025-03-25"}}, Summary: "s"}
		sg, err := Suggest(context.Background(), client, "m", doc, []float32{1, 0}, tt.neighbors, nil, 3, 3, tt.prefs, nil)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if sg.SuggestedFilename != tt.want {
			t.Errorf("%s: filename = %q, want %q", tt.name, sg.SuggestedFilename, tt.want)
		}
		if tt.prefs.DateMode == store.DateNever && len(sg.DateOptions) != 0 {
			t.Errorf("%s: date options offered: %+v", tt.name, sg.DateOptions)
		}
	}
}

func TestNamingPrefsApplyWhenTheArchiveIsEmpty(t *testing.T) {
	model := `{"suggested_dir":"Post","suggested_filename":"Brief.pdf","rationale":"r","confidence":0.5}`
	doc := &extract.Document{DocDate: "2025-03-25", Dates: []extract.DateCandidate{{Date: "2025-03-25"}}, Summary: "s"}
	for prefs, want := range map[store.NamingPrefs]string{
		{DateMode: store.DateAuto}:                         "Brief.pdf",
		{DateMode: store.DateAlways, DateFormat: "YYMMDD"}: "250325_Brief.pdf",
		{DateMode: store.DateNever}:                        "Brief.pdf",
	} {
		sg, err := Suggest(context.Background(), fakeModel(t, model, nil), "m", doc, []float32{1, 0}, nil, nil, 3, 3, prefs, nil)
		if err != nil {
			t.Fatal(err)
		}
		if sg.SuggestedFilename != want {
			t.Errorf("%+v: filename = %q, want %q", prefs, sg.SuggestedFilename, want)
		}
	}
}
