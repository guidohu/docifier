package store

import (
	"testing"
	"time"

	"docifier/internal/timing"
)

func recorder(steps map[string]time.Duration, pages, ocrPages int) *timing.Recorder {
	r := timing.New()
	for _, name := range []string{timing.Fetch, timing.Render, timing.OCR, timing.Embed, timing.Save} {
		if d, ok := steps[name]; ok {
			r.Add(name, d)
		}
	}
	r.Pages, r.OCRPages = pages, ocrPages
	return r
}

func TestProcessingStatsPerFolderAndTotals(t *testing.T) {
	db := openTestDB(t)
	ms := time.Millisecond
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.RecordProcessing(alice, StatsIndex, "top.pdf", recorder(map[string]time.Duration{timing.Render: 10 * ms, timing.OCR: 100 * ms}, 1, 1)))
	must(db.RecordProcessing(alice, StatsIndex, "A/x.pdf", recorder(map[string]time.Duration{timing.Render: 5 * ms, timing.Embed: 20 * ms}, 2, 0)))
	// A second run of the same file replaces the first.
	must(db.RecordProcessing(alice, StatsIndex, "A/x.pdf", recorder(map[string]time.Duration{timing.Render: 7 * ms, timing.Embed: 30 * ms}, 3, 0)))
	must(db.RecordProcessing(alice, StatsReview, "scan.pdf", recorder(map[string]time.Duration{timing.OCR: 50 * ms}, 1, 1)))
	must(db.RecordProcessing("bob", StatsIndex, "A/y.pdf", recorder(map[string]time.Duration{timing.OCR: 999 * ms}, 1, 1)))
	// Nothing timed, nothing stored.
	must(db.RecordProcessing(alice, StatsIndex, "A/empty.pdf", timing.New()))

	top, err := db.ProcessingInDir(alice, StatsIndex, "")
	must(err)
	if len(top) != 1 || top["top.pdf"].Pages != 1 || len(top["top.pdf"].Steps) != 2 {
		t.Errorf("top folder: %+v", top)
	}
	a, err := db.ProcessingInDir(alice, StatsIndex, "A")
	must(err)
	if x, ok := a["A/x.pdf"]; !ok || len(a) != 1 || x.Pages != 3 || x.Steps[1].MS != 30 || x.StartedAt.IsZero() {
		t.Errorf("folder A: %+v", a)
	}

	tot, err := db.ProcessingTotalsOf(alice, StatsIndex)
	must(err)
	if tot.Files != 2 || tot.Pages != 4 || tot.OCRPages != 1 || tot.Since == nil {
		t.Errorf("totals: %+v", tot)
	}
	want := []timing.Step{{Name: timing.OCR, MS: 100}, {Name: timing.Embed, MS: 30}, {Name: timing.Render, MS: 17}}
	if len(tot.Steps) != len(want) {
		t.Fatalf("steps = %v, want %v", tot.Steps, want)
	}
	for i := range want {
		if tot.Steps[i] != want[i] {
			t.Errorf("step %d = %v, want %v", i, tot.Steps[i], want[i])
		}
	}

	review, err := db.ProcessingTotalsOf(alice, StatsReview)
	must(err)
	if review.Files != 1 || review.Steps[0].MS != 50 {
		t.Errorf("review totals: %+v", review)
	}

	must(db.ClearProcessing(alice))
	if tot, _ := db.ProcessingTotalsOf(alice, StatsIndex); tot.Files != 0 || tot.Steps == nil {
		t.Errorf("after clearing: %+v", tot)
	}
	if tot, _ := db.ProcessingTotalsOf("bob", StatsIndex); tot.Files != 1 {
		t.Errorf("clearing alice's statistics touched bob's: %+v", tot)
	}
}
