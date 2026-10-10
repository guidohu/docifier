package extract

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// FoundDate is a calendar date found in a document's text.
type FoundDate struct {
	Date    string // YYYY-MM-DD
	Context string // the text around the first occurrence, whitespace collapsed
	Count   int    // how many times the date appears in the text
}

// monthNames maps month words (lowercase, accents folded to ASCII, see
// foldRune) in the languages letters commonly arrive in to month numbers:
// German, English, French, Italian, Spanish, Dutch and Portuguese, full
// names and the usual abbreviations. A few OCR/typing variants ("maerz",
// "marz" for "März") are included.
var monthNames = map[string]int{
	// German
	"januar": 1, "janner": 1, "jan": 1, "februar": 2, "feb": 2, "marz": 3, "maerz": 3, "mrz": 3,
	"april": 4, "apr": 4, "mai": 5, "juni": 6, "jun": 6, "juli": 7, "jul": 7, "august": 8, "aug": 8,
	"september": 9, "sept": 9, "sep": 9, "oktober": 10, "okt": 10, "november": 11, "nov": 11,
	"dezember": 12, "dez": 12,
	// English
	"january": 1, "february": 2, "march": 3, "mar": 3, "may": 5, "june": 6, "july": 7,
	"october": 10, "oct": 10, "december": 12, "dec": 12,
	// French
	"janvier": 1, "janv": 1, "fevrier": 2, "fevr": 2, "mars": 3, "avril": 4, "avr": 4,
	"juin": 6, "juillet": 7, "juil": 7, "aout": 8, "septembre": 9, "octobre": 10,
	"novembre": 11, "decembre": 12,
	// Italian
	"gennaio": 1, "gen": 1, "febbraio": 2, "marzo": 3, "aprile": 4, "maggio": 5, "mag": 5,
	"giugno": 6, "giu": 6, "luglio": 7, "lug": 7, "agosto": 8, "ago": 8, "settembre": 9, "set": 9,
	"ottobre": 10, "ott": 10, "dicembre": 12, "dic": 12,
	// Spanish
	"enero": 1, "ene": 1, "febrero": 2, "abril": 4, "mayo": 5, "junio": 6, "julio": 7,
	"septiembre": 9, "setiembre": 9, "octubre": 10, "noviembre": 11, "diciembre": 12,
	// Dutch
	"januari": 1, "februari": 2, "maart": 3, "mei": 5, "augustus": 8,
	// Portuguese
	"janeiro": 1, "fevereiro": 2, "marco": 3, "maio": 5, "junho": 6, "julho": 7,
	"setembro": 9, "outubro": 10, "dezembro": 12,
}

// foldRune lowercases r and reduces accented Latin letters to ASCII, so
// "März", "MÄRZ" and "Marz" (what OCR often produces) match one spelling.
// Anything else non-ASCII becomes 0x01, which no pattern matches. The
// result is always exactly one byte, so offsets in the folded string are
// offsets in the rune slice of the original text.
func foldRune(r rune) byte {
	r = unicode.ToLower(r)
	if r < 128 {
		return byte(r)
	}
	switch r {
	case 'ä', 'à', 'á', 'â', 'ã', 'å':
		return 'a'
	case 'ö', 'ò', 'ó', 'ô', 'õ':
		return 'o'
	case 'ü', 'ù', 'ú', 'û':
		return 'u'
	case 'é', 'è', 'ê', 'ë':
		return 'e'
	case 'ì', 'í', 'î', 'ï':
		return 'i'
	case 'ç':
		return 'c'
	case 'ñ':
		return 'n'
	}
	return 0x01
}

var (
	monthAlt = func() string {
		words := make([]string, 0, len(monthNames))
		for w := range monthNames {
			words = append(words, w)
		}
		// Longest first, so "juni" isn't cut short to "jun".
		sort.Slice(words, func(i, j int) bool {
			if len(words[i]) != len(words[j]) {
				return len(words[i]) > len(words[j])
			}
			return words[i] < words[j]
		})
		return strings.Join(words, "|")
	}()

	// 25. März 2025 · 25 March 2025 · 25th of March, 2025 · 1er mars 2025 ·
	// le 25 marzo 2025 · 25-Mar-2025 · 25 de marzo de 2025
	dayMonthYearRe = regexp.MustCompile(`\b(\d{1,2})(?:st|nd|rd|th|er)?[ .\-/]*(?:of |de |del |di |d')?(` + monthAlt + `)\.?,?[ \-/]*(?:de |del )?(\d{4})\b`)
	// March 25, 2025 · Mar 25th 2025
	monthDayYearRe = regexp.MustCompile(`\b(` + monthAlt + `)\.?[ ]+(\d{1,2})(?:st|nd|rd|th)?,?[ ]+(\d{4})\b`)
	// 2025-03-25 · 2025/03/25 · 2025.03.25
	isoLikeRe = regexp.MustCompile(`\b(\d{4})[-/.](\d{1,2})[-/.](\d{1,2})\b`)
	// 25.03.2025 · 25. 03. 2025 · 25.3.25 (always day first)
	dottedRe = regexp.MustCompile(`\b(\d{1,2})\. ?(\d{1,2})\. ?(\d{4}|\d{2})\b`)
	// 25/03/2025 · 03/25/2025 · 25-03-2025 · 3/25/25
	slashedRe = regexp.MustCompile(`\b(\d{1,2})([/-])(\d{1,2})[/-](\d{4}|\d{2})\b`)
)

const (
	minDateYear = 1900
	maxDateYear = 2100
	// contextRunes is how much text on each side of a date is kept as its context.
	contextRunes = 45
)

// FindDates scans text for calendar dates, written the ways letters in
// common European languages and English (US and UK) write them: "25. März
// 2025", "March 25, 2025", "25 mars 2025", "25/03/2025", "2025-03-25",
// "25.3.25", ... It returns each distinct date once, in order of first
// appearance, with the text around its first occurrence and how often it
// occurs. It finds candidates only; deciding
// which one is the document's date is up to the caller (see
// suggest.Analyze).
//
// A numeric date with slashes or hyphens is read day first (as in the UK,
// France, Italy, Germany) unless that is impossible, in which case it is
// read month first (US): 13/03/2025 and 03/13/2025 are both 13 March. A
// date like 03/04/2025, which could be either, is read day first.
func FindDates(text string) []FoundDate {
	runes := []rune(text)
	folded := make([]byte, len(runes))
	for i, r := range runes {
		folded[i] = foldRune(r)
	}
	s := string(folded)

	type hit struct {
		start, end int
		t          time.Time
	}
	var hits []hit
	add := func(loc []int, y, m, d int) {
		if y < minDateYear || y > maxDateYear {
			return
		}
		t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
		if t.Year() != y || int(t.Month()) != m || t.Day() != d { // e.g. 31 February
			return
		}
		hits = append(hits, hit{loc[0], loc[1], t})
	}
	num := func(s string) int { n, _ := strconv.Atoi(s); return n }
	// A match that continues as another number ("25.03.2025.4") or sits in
	// the middle of a longer dotted sequence (a version, an IBAN) isn't a date.
	continuesNumber := func(end int) bool {
		return end+1 < len(s) && s[end] == '.' && s[end+1] >= '0' && s[end+1] <= '9'
	}

	for _, m := range dayMonthYearRe.FindAllStringSubmatchIndex(s, -1) {
		add(m, num(s[m[6]:m[7]]), monthNames[s[m[4]:m[5]]], num(s[m[2]:m[3]]))
	}
	for _, m := range monthDayYearRe.FindAllStringSubmatchIndex(s, -1) {
		add(m, num(s[m[6]:m[7]]), monthNames[s[m[2]:m[3]]], num(s[m[4]:m[5]]))
	}
	for _, m := range isoLikeRe.FindAllStringSubmatchIndex(s, -1) {
		if !continuesNumber(m[1]) {
			add(m, num(s[m[2]:m[3]]), num(s[m[4]:m[5]]), num(s[m[6]:m[7]]))
		}
	}
	for _, m := range dottedRe.FindAllStringSubmatchIndex(s, -1) {
		if !continuesNumber(m[1]) {
			add(m, fullYear(s[m[6]:m[7]]), num(s[m[4]:m[5]]), num(s[m[2]:m[3]]))
		}
	}
	for _, m := range slashedRe.FindAllStringSubmatchIndex(s, -1) {
		a, b, y := num(s[m[2]:m[3]]), num(s[m[6]:m[7]]), fullYear(s[m[8]:m[9]])
		if len(s[m[8]:m[9]]) == 2 && s[m[4]:m[5]] == "-" {
			continue // 25-03-25 is too easily something else
		}
		day, month := a, b // day first...
		if month > 12 && day <= 12 {
			day, month = b, a // ...unless only month first is a date
		}
		add(m, y, month, day)
	}

	sort.Slice(hits, func(i, j int) bool { return hits[i].start < hits[j].start })

	var out []FoundDate
	index := map[string]int{}
	lastEnd := -1
	for _, h := range hits {
		if h.start < lastEnd { // overlaps one already taken
			continue
		}
		lastEnd = h.end
		iso := h.t.Format("2006-01-02")
		if i, seen := index[iso]; seen {
			out[i].Count++
			continue
		}
		index[iso] = len(out)
		from, to := max(h.start-contextRunes, 0), min(h.end+contextRunes, len(runes))
		out = append(out, FoundDate{Date: iso, Context: strings.Join(strings.Fields(string(runes[from:to])), " "), Count: 1})
	}
	return out
}

// fullYear turns a two-digit year into a four-digit one (00-69 → 20xx,
// 70-99 → 19xx); four digits are taken as they are.
func fullYear(s string) int {
	y, _ := strconv.Atoi(s)
	if len(s) == 2 {
		if y < 70 {
			return 2000 + y
		}
		return 1900 + y
	}
	return y
}
