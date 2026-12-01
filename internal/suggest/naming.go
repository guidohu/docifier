package suggest

import (
	"path"
	"regexp"
	"strings"
	"time"

	"docifier/internal/extract"
	"docifier/internal/store"
)

// A filename's date layout is something the archive already decides —
// "20250325_Name", "160901_Name", "Name_2016-09-01" — and a small model
// asked to follow it by prose instruction doesn't reliably do so. So the
// layout is read out of the existing example filenames here, the model only
// writes the descriptive part, and the filename is assembled in code.

// datePattern is where a filename keeps its date and how it's written.
type datePattern struct {
	Layout string // Go time layout, e.g. "20060102"
	Prefix bool   // date comes first (otherwise it's the last part)
	Sep    string // between date and name, e.g. "_"
}

// dateTokens are the date spellings recognized, as regexp + Go layout. More
// specific spellings come first so "2016-09-01" isn't read as "2016-09".
var dateTokens = []struct {
	re     string
	layout string
}{
	{`\d{4}-\d{2}-\d{2}`, "2006-01-02"},
	{`\d{4}_\d{2}_\d{2}`, "2006_01_02"},
	{`\d{4}\.\d{2}\.\d{2}`, "2006.01.02"},
	{`\d{2}\.\d{2}\.\d{4}`, "02.01.2006"},
	{`\d{2}-\d{2}-\d{4}`, "02-01-2006"},
	{`\d{2}_\d{2}_\d{4}`, "02_01_2006"},
	{`\d{8}`, "20060102"},
	{`\d{6}`, "060102"},
	{`\d{4}-\d{2}`, "2006-01"},
	{`\d{4}_\d{2}`, "2006_01"},
}

type compiledToken struct {
	layout string
	prefix *regexp.Regexp
	suffix *regexp.Regexp
}

// The separator may be absent ("20250325Umzug"); the checks in
// parseFilenameDate then make sure a token isn't cut out of a longer number.
var compiledTokens = func() []compiledToken {
	out := make([]compiledToken, len(dateTokens))
	for i, d := range dateTokens {
		out[i] = compiledToken{
			layout: d.layout,
			prefix: regexp.MustCompile(`^(` + d.re + `)([ _-]*)`),
			suffix: regexp.MustCompile(`([ _-]*)(` + d.re + `)$`),
		}
	}
	return out
}()

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// parseFilenameDate splits a filename into its date layout and the
// descriptive part (extension and date removed). ok is false when the name
// has no date at its start or end.
func parseFilenameDate(filename string) (p datePattern, name string, ok bool) {
	stem := strings.TrimSuffix(filename, path.Ext(filename))
	for _, tok := range compiledTokens {
		if m := tok.prefix.FindStringSubmatch(stem); m != nil && validDate(tok.layout, m[1]) {
			rest := stem[len(m[0]):]
			if rest == "" || !isDigit(rest[0]) {
				return datePattern{Layout: tok.layout, Prefix: true, Sep: sepFor(m[2], rest)}, rest, true
			}
		}
		if loc := tok.suffix.FindStringSubmatchIndex(stem); loc != nil && validDate(tok.layout, stem[loc[4]:loc[5]]) {
			head := stem[:loc[0]]
			if head == "" || !isDigit(head[len(head)-1]) {
				return datePattern{Layout: tok.layout, Prefix: false, Sep: sepFor(stem[loc[2]:loc[3]], head)}, head, true
			}
		}
	}
	return datePattern{}, stem, false
}

func validDate(layout, s string) bool {
	_, err := time.Parse(layout, s)
	return err == nil
}

// sepFor is the separator between date and name. A name that is only a date
// shows no separator, so "_" is assumed then.
func sepFor(sep, name string) string {
	if sep == "" && name == "" {
		return "_"
	}
	return sep
}

// namingStyle is what the example filenames of a folder agree on.
type namingStyle struct {
	Date     datePattern
	HasDate  bool
	NameBits []string // the descriptive part of each example, in order
	// NoDate is set when the user wants no date in filenames: any date the
	// model wrote into the name is removed too.
	NoDate bool
}

// detectNamingStyle works out the date layout the archive uses for files
// like this one. primary are the filenames in the most probable folder (most
// similar first); they decide the descriptive examples and, if any of them
// is dated, the date layout. Only when none of them carries a date are the
// other similar files (fallback) consulted: a folder with a few undated
// files shouldn't stop a new file being dated when everything similar to it
// is. Where the files disagree, the most common layout wins and the more
// similar file breaks ties; the separator is then the most common one used
// with that layout.
func detectNamingStyle(primary, fallback []string) namingStyle {
	var st namingStyle
	var parsed []datePattern
	for _, ex := range primary {
		p, name, ok := parseFilenameDate(ex)
		st.NameBits = append(st.NameBits, name)
		if ok {
			parsed = append(parsed, p)
		}
	}
	if len(parsed) == 0 {
		for _, ex := range fallback {
			if p, _, ok := parseFilenameDate(ex); ok {
				parsed = append(parsed, p)
			}
		}
		if len(st.NameBits) == 0 {
			for _, ex := range fallback {
				_, name, _ := parseFilenameDate(ex)
				st.NameBits = append(st.NameBits, name)
			}
		}
	}
	if len(parsed) == 0 {
		return st
	}

	type layoutKey struct {
		layout string
		prefix bool
	}
	counts := map[layoutKey]int{}
	var order []layoutKey
	for _, p := range parsed {
		k := layoutKey{p.Layout, p.Prefix}
		if counts[k] == 0 {
			order = append(order, k)
		}
		counts[k]++
	}
	best := order[0]
	for _, k := range order {
		if counts[k] > counts[best] {
			best = k
		}
	}

	sepCounts := map[string]int{}
	var sepOrder []string
	for _, p := range parsed {
		if (layoutKey{p.Layout, p.Prefix}) != best {
			continue
		}
		if sepCounts[p.Sep] == 0 {
			sepOrder = append(sepOrder, p.Sep)
		}
		sepCounts[p.Sep]++
	}
	sep := sepOrder[0]
	for _, c := range sepOrder {
		if sepCounts[c] > sepCounts[sep] {
			sep = c
		}
	}

	st.HasDate = true
	st.Date = datePattern{Layout: best.layout, Prefix: best.prefix, Sep: sep}
	return st
}

// goLayouts are the Go time layouts of store.DateFormats.
var goLayouts = map[string]string{
	"YYYY-MM-DD": "2006-01-02",
	"YYYYMMDD":   "20060102",
	"YYMMDD":     "060102",
	"YYYY_MM_DD": "2006_01_02",
	"YYYY.MM.DD": "2006.01.02",
	"DD.MM.YYYY": "02.01.2006",
	"DD-MM-YYYY": "02-01-2006",
	"DD_MM_YYYY": "02_01_2006",
}

// defaultDate is how a filename is dated when the user always wants a date
// in the folder's format but the folder has none to follow.
var defaultDate = datePattern{Layout: "2006-01-02", Prefix: true, Sep: "_"}

// withPrefs adjusts the folder's naming style to the user's preferences:
//   - Never: no date, and dates the model wrote into the name are removed.
//   - Auto: dated only when the folder is (as detected).
//   - Always: dated even when the folder isn't.
//
// A chosen format puts the date first in that spelling; without one the
// folder's own layout and position are kept (YYYY-MM-DD first when the
// folder has none). A folder whose files start with their date keeps its
// separator either way.
func (st namingStyle) withPrefs(p store.NamingPrefs) namingStyle {
	switch p.Mode() {
	case store.DateNever:
		st.HasDate, st.Date, st.NoDate = false, datePattern{}, true
		return st
	case store.DateAlways:
		if !st.HasDate {
			st.HasDate, st.Date = true, defaultDate
		}
	}
	if !st.HasDate {
		return st
	}
	if layout, ok := goLayouts[p.DateFormat]; ok {
		sep := "_"
		if st.Date.Prefix && st.Date.Sep != "" {
			sep = st.Date.Sep
		}
		st.Date = datePattern{Layout: layout, Prefix: true, Sep: sep}
	}
	return st
}

// datePart renders the document's issue date (ISO) in the style's layout.
// Empty when the style has no date or the issue date is unknown.
func (st namingStyle) datePart(isoDate string) string {
	if !st.HasDate {
		return ""
	}
	t, err := time.Parse("2006-01-02", isoDate)
	if err != nil {
		return ""
	}
	return t.Format(st.Date.Layout)
}

// buildFilename combines the model's descriptive name with the date in the
// folder's style. A date the document doesn't have is left out, not guessed.
func (st namingStyle) buildFilename(name, isoDate string) string {
	if st.HasDate || st.NoDate {
		name = stripDates(name)
	}
	name = cleanName(name)
	if name == "" {
		name = "Dokument"
	}
	date := st.datePart(isoDate)
	switch {
	case date == "":
		return name + ".pdf"
	case st.Date.Prefix:
		return date + st.Date.Sep + name + ".pdf"
	default:
		return name + st.Date.Sep + date + ".pdf"
	}
}

// now is the clock, replaceable in tests.
var now = time.Now

// dateOptions lists the filename each candidate date would give, most
// likely first, plus a final "no date" option. Without a date in the
// folder's style every choice would give the same filename, so there are no
// options then. When the folder's files are dated but the document has no
// date we could find, today's date is offered, and used by default: a new
// file should follow the folder's convention even when the date is only
// the day it was filed.
func (st namingStyle) dateOptions(name string, dates []extract.DateCandidate) []DateOption {
	if !st.HasDate {
		return nil
	}
	if len(dates) == 0 {
		dates = []extract.DateCandidate{{Date: now().Format("2006-01-02"), Label: "Today (no date found in the document)"}}
	}
	out := make([]DateOption, 0, len(dates)+1)
	for _, d := range dates {
		out = append(out, DateOption{Date: d.Date, Label: d.Label, Probability: d.Probability, Filename: st.buildFilename(name, d.Date)})
	}
	return append(out, DateOption{Label: "No date", Filename: st.buildFilename(name, "")})
}

var anyDate = regexp.MustCompile(`\d{4}-\d{2}-\d{2}|\d{2}[._-]\d{2}[._-]\d{4}|\d{6,8}`)

// stripDates removes date-looking tokens from a model-written name; the
// date is added separately, so one left in would appear twice.
func stripDates(s string) string {
	return anyDate.ReplaceAllString(s, "")
}

var (
	unsafeNameChars = regexp.MustCompile(`[/\\:*?"<>|]`)
	spaces          = regexp.MustCompile(`\s+`)
	repeatedSep     = regexp.MustCompile(`[_-]{2,}`)
)

// cleanName makes a model-written name safe as a filename part: no
// extension, path or reserved characters, no whitespace runs, no dangling
// separators.
func cleanName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, path.Ext(s))
	s = unsafeNameChars.ReplaceAllString(s, "")
	s = spaces.ReplaceAllString(s, "_")
	s = repeatedSep.ReplaceAllString(s, "_")
	return strings.Trim(s, "_- .")
}
