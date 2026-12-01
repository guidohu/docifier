package store

import (
	"database/sql"
	"sort"
	"time"
)

// SuggestionQuality is how often the user kept what docifier suggested, from
// the decisions recorded when documents were accepted (the corrections
// table): the folder, the filename, or both, unchanged. Undoing a filing
// takes its decision out again.
type SuggestionQuality struct {
	QualityCounts
	Since  *time.Time     `json:"since,omitempty"` // the earliest decision counted
	Months []QualityMonth `json:"months"`          // newest first, only months with decisions
}

// QualityCounts counts decisions and how many kept each part of the
// suggestion.
type QualityCounts struct {
	Decisions    int `json:"decisions"`
	FolderKept   int `json:"folderKept"`
	FilenameKept int `json:"filenameKept"`
	BothKept     int `json:"bothKept"`
}

// QualityMonth is one calendar month (UTC) of decisions.
type QualityMonth struct {
	Month string `json:"month"` // "2026-11"
	QualityCounts
}

// sameDir compares two stored folders; the archive root is stored as "."
// or "".
func sameDir(a, b string) bool {
	norm := func(d string) string {
		if d == "." || d == "/" {
			return ""
		}
		return d
	}
	return norm(a) == norm(b)
}

// SuggestionQualityOf sums up the user's decisions, overall and for the
// latest maxMonths months that have any. Decisions without a recorded
// suggestion (from versions that didn't store one) are left out.
func (d *DB) SuggestionQualityOf(user string, maxMonths int) (SuggestionQuality, error) {
	q := SuggestionQuality{Months: []QualityMonth{}}
	rows, err := d.Query(`SELECT suggested_dir, suggested_filename, final_dir, final_filename, created_at
		FROM corrections WHERE username = ?`, user)
	if err != nil {
		return q, err
	}
	defer rows.Close()
	byMonth := map[string]*QualityMonth{}
	for rows.Next() {
		var sdir, sname sql.NullString
		var fdir, fname string
		var at time.Time
		if err := rows.Scan(&sdir, &sname, &fdir, &fname, &at); err != nil {
			return q, err
		}
		if sdir.String == "" && sname.String == "" {
			continue
		}
		folder := sameDir(sdir.String, fdir)
		name := sname.String == fname
		add := func(c *QualityCounts) {
			c.Decisions++
			if folder {
				c.FolderKept++
			}
			if name {
				c.FilenameKept++
			}
			if folder && name {
				c.BothKept++
			}
		}
		add(&q.QualityCounts)
		key := at.UTC().Format("2006-01")
		m := byMonth[key]
		if m == nil {
			m = &QualityMonth{Month: key}
			byMonth[key] = m
		}
		add(&m.QualityCounts)
		if q.Since == nil || at.Before(*q.Since) {
			t := at.UTC()
			q.Since = &t
		}
	}
	if err := rows.Err(); err != nil {
		return q, err
	}
	for _, m := range byMonth {
		q.Months = append(q.Months, *m)
	}
	sort.Slice(q.Months, func(i, j int) bool { return q.Months[i].Month > q.Months[j].Month })
	if maxMonths > 0 && len(q.Months) > maxMonths {
		q.Months = q.Months[:maxMonths]
	}
	return q, nil
}
