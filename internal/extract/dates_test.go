package extract

import (
	"strings"
	"testing"
)

func dateStrings(text string) []string {
	var out []string
	for _, d := range FindDates(text) {
		out = append(out, d.Date)
	}
	return out
}

func TestFindDatesRecognizesCommonLetterFormats(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{"german long", "Musterstadt, 25. März 2025", "2025-03-25"},
		{"german without umlaut (OCR)", "Musterstadt, den 25. Marz 2025", "2025-03-25"},
		{"german ae", "25. Maerz 2025", "2025-03-25"},
		{"german upper case", "25. MÄRZ 2025", "2025-03-25"},
		{"german abbreviated", "25. Okt. 2025", "2025-10-25"},
		{"german jänner", "1. Jänner 2025", "2025-01-01"},
		{"german dotted", "Datum: 25.03.2025", "2025-03-25"},
		{"german dotted single digits", "am 5.3.2025", "2025-03-05"},
		{"german dotted spaced", "25. 03. 2025", "2025-03-25"},
		{"german dotted two-digit year", "25.03.25", "2025-03-25"},
		{"iso", "Ref 2025-03-25", "2025-03-25"},
		{"iso slashes", "2025/03/25", "2025-03-25"},
		{"uk long", "25 March 2025", "2025-03-25"},
		{"uk ordinal", "25th March 2025", "2025-03-25"},
		{"uk of", "the 1st of April, 2025", "2025-04-01"},
		{"uk abbreviated", "25 Mar 2025", "2025-03-25"},
		{"us long", "March 25, 2025", "2025-03-25"},
		{"us ordinal", "Mar 25th 2025", "2025-03-25"},
		{"us abbreviated with dot", "Sept. 3, 2025", "2025-09-03"},
		{"us numeric", "03/25/2025", "2025-03-25"},
		{"us numeric two-digit year", "3/25/25", "2025-03-25"},
		{"uk/fr/it numeric", "25/03/2025", "2025-03-25"},
		{"hyphenated", "25-03-2025", "2025-03-25"},
		{"hyphenated month name", "25-Mar-2025", "2025-03-25"},
		{"french", "le 25 mars 2025", "2025-03-25"},
		{"french first", "1er mars 2025", "2025-03-01"},
		{"french accents", "Paris, le 3 février 2025 / 12 août 2025 / 9 décembre 2025", "2025-02-03"},
		{"italian", "Milano, 25 marzo 2025", "2025-03-25"},
		{"italian abbreviated", "25 set 2025", "2025-09-25"},
		{"spanish", "25 de marzo de 2025", "2025-03-25"},
		{"dutch", "25 maart 2025", "2025-03-25"},
		{"portuguese", "25 de março de 2025", "2025-03-25"},
	}
	for _, tt := range tests {
		got := dateStrings(tt.text)
		if len(got) == 0 || got[0] != tt.want {
			t.Errorf("%s: FindDates(%q) = %v, want it to start with %s", tt.name, tt.text, got, tt.want)
		}
	}
}

func TestFindDatesAmbiguousNumericIsDayFirstUnlessImpossible(t *testing.T) {
	for text, want := range map[string]string{
		"03/04/2025": "2025-04-03", // could be either: day first
		"13/03/2025": "2025-03-13",
		"03/13/2025": "2025-03-13", // only month first is a date
	} {
		if got := dateStrings(text); len(got) != 1 || got[0] != want {
			t.Errorf("%s = %v, want [%s]", text, got, want)
		}
	}
}

// The reported case: several dates on a letter, in order of appearance, each
// once, with the text around it.
func TestFindDatesReturnsDistinctDatesInOrderWithContext(t *testing.T) {
	text := "Musterstadt, 25. März 2025\nBetreff: Adressänderung\nBitte bis zum 28. April 2025 antworten.\nBestätigung vom 25.03.2025."
	got := FindDates(text)
	if len(got) != 2 || got[0].Date != "2025-03-25" || got[1].Date != "2025-04-28" {
		t.Fatalf("got %+v", got)
	}
	if !strings.Contains(got[0].Context, "Musterstadt, 25. März 2025") || !strings.Contains(got[1].Context, "bis zum 28. April 2025 antworten") {
		t.Errorf("unexpected context: %+v", got)
	}
	if strings.Contains(got[1].Context, "\n") {
		t.Errorf("context should be one line: %q", got[1].Context)
	}
}

func TestFindDatesIgnoresThingsThatAreNotDates(t *testing.T) {
	for _, text := range []string{
		"no dates here at all",
		"31.02.2025",      // no such day
		"32.01.2025",      // no such day
		"25.13.2025",      // no such month
		"Version 1.2.3.4", // dotted number
		"IBAN CH93 0076 2011 6238 5295 7",
		"Betrag 1.234.567,89",
		"25.03.2025.4", // continues as another number
		"Rechnung 12 Marzipan 2025",
		"25. März",   // no year
		"März 2025",  // no day
		"12.05.1850", // implausible year
		"25-03-25",   // two-digit year with hyphens is too ambiguous
	} {
		if got := dateStrings(text); len(got) != 0 {
			t.Errorf("%q: expected no dates, got %v", text, got)
		}
	}
}

func TestFindDatesKeepsOnlyTheFirstOfRepeatedDates(t *testing.T) {
	if got := dateStrings("25.03.2025 und 25. März 2025 und 2025-03-25"); len(got) != 1 {
		t.Errorf("got %v", got)
	}
}

func TestFindDatesContextKeepsOriginalAccents(t *testing.T) {
	got := FindDates("Bestätigung: 25. März 2025 – Grüße")
	if len(got) != 1 || !strings.Contains(got[0].Context, "März") || !strings.Contains(got[0].Context, "Grüße") {
		t.Errorf("got %+v", got)
	}
}

func TestFindDatesCountsOccurrences(t *testing.T) {
	got := FindDates("Musterstadt, 25. März 2025 ... Zeitraum 25.03.2025 - 31.03.2025 ... Musterstadt, 25.03.2025")
	if len(got) != 2 || got[0].Date != "2025-03-25" || got[0].Count != 3 || got[1].Date != "2025-03-31" || got[1].Count != 1 {
		t.Errorf("got %+v", got)
	}
}
