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
