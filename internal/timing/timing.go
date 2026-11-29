// Package timing records how long each step of processing one document
// took (fetching it, rendering its pages, OCR, embedding, model calls, ...),
// so the UI can show where indexing and the review queue spend their time.
package timing

import "time"

// The steps a document goes through. Archive indexing uses Fetch, Render,
// OCR, Embed and Save; the review queue adds Retrieve, Analyze and Suggest.
const (
	Fetch    = "fetch"    // get the file (a download for ownCloud)
	Render   = "render"   // render pages and read their text layer
	OCR      = "ocr"      // read scanned pages with the OCR engine
	Embed    = "embed"    // embedding model call
	Save     = "save"     // write the result to the database
	Retrieve = "retrieve" // load the catalog, find similar documents
	Analyze  = "analyze"  // language model: dates and summary
	Suggest  = "suggest"  // language model: filename (and folder)
)

// Step is the time spent in one step.
type Step struct {
	Name string `json:"name"`
	MS   int64  `json:"ms"`
}

// Recorder collects the steps of one document. All methods do nothing on a
// nil Recorder, so callers that don't care can pass nil.
type Recorder struct {
	Started  time.Time
	Pages    int // pages read
	OCRPages int // of those, read by the OCR engine
	steps    []Step
	micros   map[string]int64
}

// New starts recording now.
func New() *Recorder {
	return &Recorder{Started: time.Now(), micros: map[string]int64{}}
}

// Add adds d to the step's time; a step can be timed in several pieces.
func (r *Recorder) Add(step string, d time.Duration) {
	if r == nil {
		return
	}
	if _, ok := r.micros[step]; !ok {
		r.steps = append(r.steps, Step{Name: step})
	}
	r.micros[step] += d.Microseconds()
}

// Since adds the time from start until now to the step.
func (r *Recorder) Since(step string, start time.Time) {
	r.Add(step, time.Since(start))
}

// Steps returns the steps in the order they were first timed, rounded to
// milliseconds.
func (r *Recorder) Steps() []Step {
	if r == nil {
		return nil
	}
	out := make([]Step, len(r.steps))
	for i, s := range r.steps {
		out[i] = Step{Name: s.Name, MS: (r.micros[s.Name] + 500) / 1000}
	}
	return out
}

// Total is the time since recording started.
func (r *Recorder) Total() time.Duration {
	if r == nil {
		return 0
	}
	return time.Since(r.Started)
}
