package store

import (
	"encoding/json"
	"fmt"
	stdpath "path"
	"sort"
	"time"

	"docifier/internal/timing"
)

// Kinds of processing statistics: a file of the archive being indexed, or
// a new document going through the review pipeline.
const (
	StatsIndex  = "index"
	StatsReview = "review"
)

// ProcessingStats is how long processing one file took, step by step. Only
// the latest run of each file is kept.
type ProcessingStats struct {
	Path      string        `json:"path"`
	StartedAt time.Time     `json:"startedAt"`
	TotalMS   int64         `json:"totalMs"`
	Pages     int           `json:"pages,omitempty"`
	OCRPages  int           `json:"ocrPages,omitempty"`
	Steps     []timing.Step `json:"steps"`
}

// statsDir is the folder of path as stored: "" for the top folder.
func statsDir(path string) string {
	d := stdpath.Dir(path)
	if d == "." || d == "/" {
		return ""
	}
	return d
}

// RecordProcessing stores what rec timed for one file of the given kind
// (StatsIndex or StatsReview), replacing an earlier run of the same file.
// A recorder that timed nothing is not stored.
func (d *DB) RecordProcessing(user, kind, path string, rec *timing.Recorder) error {
	steps := rec.Steps()
	if len(steps) == 0 {
		return nil
	}
	stepsJSON, err := json.Marshal(steps)
	if err != nil {
		return err
	}
	_, err = d.Exec(`
		INSERT INTO processing_stats (username, kind, path, dir, started_at, total_ms, pages, ocr_pages, steps_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(username, kind, path) DO UPDATE SET
			dir=excluded.dir,
			started_at=excluded.started_at,
			total_ms=excluded.total_ms,
			pages=excluded.pages,
			ocr_pages=excluded.ocr_pages,
			steps_json=excluded.steps_json`,
		user, kind, path, statsDir(path), rec.Started.UTC().Format(time.RFC3339), rec.Total().Milliseconds(),
		rec.Pages, rec.OCRPages, string(stepsJSON))
	return err
}

// ProcessingInDir returns the statistics of the given kind for the files
// directly in dir ("" for the top folder), by path.
func (d *DB) ProcessingInDir(user, kind, dir string) (map[string]ProcessingStats, error) {
	rows, err := d.Query(`SELECT path, started_at, total_ms, pages, ocr_pages, steps_json
		FROM processing_stats WHERE username = ? AND kind = ? AND dir = ?`, user, kind, dir)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ProcessingStats{}
	for rows.Next() {
		var s ProcessingStats
		var started, stepsJSON string
		if err := rows.Scan(&s.Path, &started, &s.TotalMS, &s.Pages, &s.OCRPages, &stepsJSON); err != nil {
			return nil, err
		}
		s.StartedAt, _ = time.Parse(time.RFC3339, started)
		if err := json.Unmarshal([]byte(stepsJSON), &s.Steps); err != nil {
			return nil, fmt.Errorf("steps of %s: %w", s.Path, err)
		}
		out[s.Path] = s
	}
	return out, rows.Err()
}

// ProcessingTotals sums up the statistics of one kind: how many files, how
// long they took in all, how many pages were read (by OCR), and the time
// spent in each step, longest first.
type ProcessingTotals struct {
	Files    int           `json:"files"`
	TotalMS  int64         `json:"totalMs"`
	Pages    int           `json:"pages"`
	OCRPages int           `json:"ocrPages"`
	Steps    []timing.Step `json:"steps"`
	Since    *time.Time    `json:"since,omitempty"` // the earliest run counted
}

// ProcessingTotalsOf sums up the user's statistics of the given kind.
func (d *DB) ProcessingTotalsOf(user, kind string) (ProcessingTotals, error) {
	t := ProcessingTotals{Steps: []timing.Step{}}
	rows, err := d.Query(`SELECT started_at, total_ms, pages, ocr_pages, steps_json
		FROM processing_stats WHERE username = ? AND kind = ?`, user, kind)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	byStep := map[string]int64{}
	for rows.Next() {
		var started, stepsJSON string
		var total int64
		var pages, ocrPages int
		if err := rows.Scan(&started, &total, &pages, &ocrPages, &stepsJSON); err != nil {
			return t, err
		}
		var steps []timing.Step
		if json.Unmarshal([]byte(stepsJSON), &steps) != nil {
			continue
		}
		t.Files++
		t.TotalMS += total
		t.Pages += pages
		t.OCRPages += ocrPages
		for _, s := range steps {
			byStep[s.Name] += s.MS
		}
		if at, err := time.Parse(time.RFC3339, started); err == nil && (t.Since == nil || at.Before(*t.Since)) {
			t.Since = &at
		}
	}
	if err := rows.Err(); err != nil {
		return t, err
	}
	for name, ms := range byStep {
		t.Steps = append(t.Steps, timing.Step{Name: name, MS: ms})
	}
	sort.Slice(t.Steps, func(i, j int) bool {
		if t.Steps[i].MS != t.Steps[j].MS {
			return t.Steps[i].MS > t.Steps[j].MS
		}
		return t.Steps[i].Name < t.Steps[j].Name
	})
	return t, nil
}

// ClearProcessing forgets all of the user's statistics.
func (d *DB) ClearProcessing(user string) error {
	_, err := d.Exec(`DELETE FROM processing_stats WHERE username = ?`, user)
	return err
}
