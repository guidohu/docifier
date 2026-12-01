// Package timing records how long each step of processing one document
// took (fetching it, rendering its pages, OCR, embedding, model calls, ...),
// so the UI can show where indexing and the review queue spend their time.
package timing

import (
	"sync"
	"time"
)

// The steps a document goes through. Archive indexing uses Fetch, Render,
// OCR, Embed and Save; the review queue adds Retrieve, Analyze and Suggest,
// and TextLayer for a user who has docifier make scans searchable.
const (
	Fetch    = "fetch"    // get the file (a download for ownCloud)
	Render   = "render"   // render pages and read their text layer
	OCR      = "ocr"      // read scanned pages with the OCR engine
	Embed    = "embed"    // embedding model call
	Save     = "save"     // write the result to the database
	Retrieve = "retrieve" // load the catalog, find similar documents
	Analyze  = "analyze"  // language model: dates and summary
	Suggest  = "suggest"  // language model: filename (and folder)
	// TextLayer is making a scan searchable: reading the pages past the
	// first few and adding the invisible text layer to the file.
	TextLayer = "textlayer"
)

// Step is the time spent in one step.
type Step struct {
	Name string `json:"name"`
	MS   int64  `json:"ms"`
}

// Recorder collects the steps of one document. All methods do nothing on a
// nil Recorder, so callers that don't care can pass nil. The methods are
// safe to call while another goroutine reads Live, which is how the UI
// follows a document while it is being processed.
type Recorder struct {
	Started time.Time
	// Pages read, and of those, read by the OCR engine. Set them with
	// SetPages while the document may be watched through Live.
	Pages    int
	OCRPages int

	mu        sync.Mutex
	steps     []Step
	micros    map[string]int64
	running   string // step begun but not yet timed, "" if none
	runningAt time.Time
	note      string
	ended     time.Time
}

// Live is a snapshot of a document's processing as it goes on.
type Live struct {
	Steps     []Step `json:"steps"`               // steps timed so far, in the order first timed
	Running   string `json:"running,omitempty"`   // the step going on right now
	RunningMS int64  `json:"runningMs,omitempty"` // how long it has been going on
	ElapsedMS int64  `json:"elapsedMs"`           // since the document was started
	Pages     int    `json:"pages,omitempty"`
	OCRPages  int    `json:"ocrPages,omitempty"`
	Note      string `json:"note,omitempty"` // something worth knowing, e.g. why a fallback was taken
	Done      bool   `json:"done"`           // the document is finished
}

// New starts recording now.
func New() *Recorder {
	return &Recorder{Started: time.Now(), micros: map[string]int64{}}
}

// Begin says the step starts now, so Live reports it as running until its
// time is added, and returns the start time to pass to Since. On a nil
// Recorder it just returns the time.
func (r *Recorder) Begin(step string) time.Time {
	now := time.Now()
	if r == nil {
		return now
	}
	r.mu.Lock()
	r.running, r.runningAt = step, now
	r.mu.Unlock()
	return now
}

// Add adds d to the step's time; a step can be timed in several pieces.
func (r *Recorder) Add(step string, d time.Duration) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.micros == nil {
		r.micros = map[string]int64{}
	}
	if _, ok := r.micros[step]; !ok {
		r.steps = append(r.steps, Step{Name: step})
	}
	r.micros[step] += d.Microseconds()
	if r.running == step {
		r.running = ""
	}
}

// Since adds the time from start until now to the step.
func (r *Recorder) Since(step string, start time.Time) {
	r.Add(step, time.Since(start))
}

// SetPages records how many pages were read, and how many of them by OCR.
func (r *Recorder) SetPages(pages, ocrPages int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.Pages, r.OCRPages = pages, ocrPages
	r.mu.Unlock()
}

// SetNote leaves a short remark for whoever watches through Live.
func (r *Recorder) SetNote(note string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.note = note
	r.mu.Unlock()
}

// End says the document is finished: Live stops counting time.
func (r *Recorder) End() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.ended.IsZero() {
		r.ended = time.Now()
	}
	r.running = ""
	r.mu.Unlock()
}

// Steps returns the steps in the order they were first timed, rounded to
// milliseconds.
func (r *Recorder) Steps() []Step {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stepsLocked()
}

func (r *Recorder) stepsLocked() []Step {
	out := make([]Step, len(r.steps))
	for i, s := range r.steps {
		out[i] = Step{Name: s.Name, MS: (r.micros[s.Name] + 500) / 1000}
	}
	return out
}

// Total is the time since recording started (until End, once called).
func (r *Recorder) Total() time.Duration {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.ended.IsZero() {
		return r.ended.Sub(r.Started)
	}
	return time.Since(r.Started)
}

// Live reports where the document is at.
func (r *Recorder) Live() Live {
	if r == nil {
		return Live{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	l := Live{
		Steps:    r.stepsLocked(),
		Running:  r.running,
		Pages:    r.Pages,
		OCRPages: r.OCRPages,
		Note:     r.note,
		Done:     !r.ended.IsZero(),
	}
	end := now
	if l.Done {
		end = r.ended
	}
	l.ElapsedMS = end.Sub(r.Started).Milliseconds()
	if l.Running != "" {
		l.RunningMS = now.Sub(r.runningAt).Milliseconds()
	}
	return l
}
