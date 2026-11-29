package timing

import (
	"testing"
	"time"
)

func TestRecorderAddsUpStepsInOrder(t *testing.T) {
	r := New()
	r.Add(OCR, 1500*time.Microsecond)
	r.Add(Fetch, 2*time.Millisecond)
	r.Add(OCR, 1*time.Millisecond)
	got := r.Steps()
	want := []Step{{OCR, 3}, {Fetch, 2}}
	if len(got) != len(want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("step %d = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestNilRecorderDoesNothing(t *testing.T) {
	var r *Recorder
	r.Add(OCR, time.Second)
	r.Since(Fetch, time.Now())
	if r.Steps() != nil || r.Total() != 0 {
		t.Error("a nil recorder recorded something")
	}
}

func TestLiveFollowsTheRunningStep(t *testing.T) {
	r := New()
	if l := r.Live(); l.Running != "" || l.Done || len(l.Steps) != 0 {
		t.Fatalf("fresh recorder: %+v", l)
	}

	start := r.Begin(Fetch)
	if l := r.Live(); l.Running != Fetch {
		t.Errorf("running = %q, want %q", l.Running, Fetch)
	}
	r.Since(Fetch, start)
	r.SetPages(3, 1)
	r.Begin(OCR)
	l := r.Live()
	if l.Running != OCR || len(l.Steps) != 1 || l.Steps[0].Name != Fetch || l.Pages != 3 || l.OCRPages != 1 {
		t.Errorf("after fetch: %+v", l)
	}

	r.SetNote("no text")
	r.End()
	l = r.Live()
	if !l.Done || l.Running != "" || l.Note != "no text" {
		t.Errorf("after end: %+v", l)
	}
	if again := r.Live(); again.ElapsedMS != l.ElapsedMS {
		t.Errorf("elapsed time kept counting after End: %d, then %d", l.ElapsedMS, again.ElapsedMS)
	}
}

func TestNilRecorderBeginReturnsNow(t *testing.T) {
	var r *Recorder
	if r.Begin(OCR).IsZero() {
		t.Error("Begin on a nil recorder returned no time")
	}
	r.SetPages(1, 1)
	r.SetNote("x")
	r.End()
	if l := r.Live(); l.Running != "" || l.Done {
		t.Errorf("nil recorder live = %+v", l)
	}
}
