package store

import (
	"testing"
	"time"
)

func TestSuggestionQualityCountsWhatWasKept(t *testing.T) {
	db := openTestDB(t)
	ins := func(at time.Time, sdir, sname, fdir, fname string) {
		t.Helper()
		id, err := db.InsertCorrection(alice, "text", "", sdir, sname, fdir, fname, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE corrections SET created_at = ? WHERE id = ?`, at, id); err != nil {
			t.Fatal(err)
		}
	}
	oct := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	nov := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	ins(oct, "Bills", "a.pdf", "Bills", "a.pdf")         // both kept
	ins(oct, "Bills", "b.pdf", "Tax", "b.pdf")           // filename kept
	ins(nov, "Bills", "c.pdf", "Bills", "c-renamed.pdf") // folder kept
	ins(nov, ".", "d.pdf", "", "d.pdf")                  // root either way: both kept
	ins(nov, "", "", "Bills", "e.pdf")                   // no suggestion recorded: left out
	db.InsertCorrection("bob", "t", "", "X", "x.pdf", "Y", "y.pdf", nil)

	q, err := db.SuggestionQualityOf(alice, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := QualityCounts{Decisions: 4, FolderKept: 3, FilenameKept: 3, BothKept: 2}
	if q.QualityCounts != want {
		t.Errorf("totals = %+v, want %+v", q.QualityCounts, want)
	}
	if q.Since == nil || !q.Since.Equal(oct) {
		t.Errorf("since = %v, want %v", q.Since, oct)
	}
	if len(q.Months) != 2 || q.Months[0].Month != "2026-11" || q.Months[1].Month != "2026-10" {
		t.Fatalf("months = %+v", q.Months)
	}
	if got := q.Months[0].QualityCounts; got != (QualityCounts{Decisions: 2, FolderKept: 2, FilenameKept: 1, BothKept: 1}) {
		t.Errorf("November = %+v", got)
	}
	if got := q.Months[1].QualityCounts; got != (QualityCounts{Decisions: 2, FolderKept: 1, FilenameKept: 2, BothKept: 1}) {
		t.Errorf("October = %+v", got)
	}

	if q, _ := db.SuggestionQualityOf(alice, 1); len(q.Months) != 1 || q.Decisions != 4 {
		t.Errorf("maxMonths limits the months, not the totals: %+v", q)
	}
	if q, _ := db.SuggestionQualityOf("carol", 0); q.Decisions != 0 || q.Months == nil {
		t.Errorf("no decisions: %+v", q)
	}
}
