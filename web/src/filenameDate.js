// Reading and replacing the date in an archive filename, so an existing file
// can serve as a template: "20250325_Umzug.pdf" with 2026-01-14 picked gives
// "20260114_Umzug.pdf". The spellings and rules mirror the server's
// (internal/suggest/naming.go): a date sits at the start or the end of the
// name, possibly glued to it, and is never cut out of a longer number.

// More specific spellings come first so "2016-09-01" isn't read as "2016-09".
const formats = [
  'YYYY-MM-DD',
  'YYYY_MM_DD',
  'YYYY.MM.DD',
  'DD.MM.YYYY',
  'DD-MM-YYYY',
  'DD_MM_YYYY',
  'YYYYMMDD',
  'YYMMDD',
  'YYYY-MM',
  'YYYY_MM',
]

const escape = (s) => s.replace(/[.]/g, '\\.')
const tokenRe = (fmt) => escape(fmt).replace(/YYYY/g, '\\d{4}').replace(/YY|MM|DD/g, '\\d{2}')

const compiled = formats.map((fmt) => ({
  fmt,
  prefix: new RegExp(`^(${tokenRe(fmt)})([ _-]*)`),
  suffix: new RegExp(`([ _-]*)(${tokenRe(fmt)})$`),
}))

const isDigit = (c) => c >= '0' && c <= '9'

// parseDate reads s (already known to match fmt's shape) as {y, m, d}, or
// null when it isn't a real date. Two-digit years follow Go: 69–99 are 19xx.
function parseDate(fmt, s) {
  const at = (tok) => {
    const i = fmt.indexOf(tok)
    return i < 0 ? null : Number(s.slice(i, i + tok.length))
  }
  let y = at('YYYY')
  if (y === null) {
    const yy = at('YY')
    y = yy >= 69 ? 1900 + yy : 2000 + yy
  }
  const m = at('MM')
  const d = at('DD') ?? 1
  if (m < 1 || m > 12 || d < 1 || d > new Date(Date.UTC(y, m, 0)).getUTCDate()) return null
  return { y, m, d }
}

function splitExt(filename) {
  const dot = filename.lastIndexOf('.')
  return dot > 0 ? [filename.slice(0, dot), filename.slice(dot)] : [filename, '']
}

// findFilenameDate locates the date in a filename: its format, where it sits
// in the stem, and the separator between it and the rest. null if none.
export function findFilenameDate(filename) {
  const [stem] = splitExt(filename)
  for (const { fmt, prefix, suffix } of compiled) {
    const p = stem.match(prefix)
    if (p && parseDate(fmt, p[1])) {
      const rest = stem.slice(p[0].length)
      if (rest === '' || !isDigit(rest[0])) {
        return { fmt, prefix: true, start: 0, end: p[1].length, sep: p[2] }
      }
    }
    const s = stem.match(suffix)
    if (s && parseDate(fmt, s[2])) {
      const head = stem.slice(0, s.index)
      if (head === '' || !isDigit(head[head.length - 1])) {
        const start = stem.length - s[2].length
        return { fmt, prefix: false, start, end: stem.length, sep: s[1] }
      }
    }
  }
  return null
}

// formatDate writes an ISO date (YYYY-MM-DD) in fmt.
function formatDate(fmt, iso) {
  const [y, m, d] = iso.split('-')
  return fmt.replace(/YYYY|YY|MM|DD/g, (t) => ({ YYYY: y, YY: y.slice(2), MM: m, DD: d })[t])
}

const isoDate = /^\d{4}-\d{2}-\d{2}$/

// fromTemplate turns an existing filename into one for this document: its
// date is replaced by isoDate in the same spelling, or — with no date
// picked — dropped along with its separator. A template without a date is
// taken as it is. The extension is the document's own (ext, e.g. ".pdf").
export function fromTemplate(template, isoDateValue, ext) {
  let [stem, templateExt] = splitExt(template)
  const found = findFilenameDate(template)
  if (found) {
    if (isoDateValue && isoDate.test(isoDateValue)) {
      stem = stem.slice(0, found.start) + formatDate(found.fmt, isoDateValue) + stem.slice(found.end)
    } else {
      // A name that is nothing but its date keeps it rather than go empty.
      const rest = found.prefix ? stem.slice(found.end + found.sep.length) : stem.slice(0, found.start - found.sep.length)
      if (rest) stem = rest
    }
  }
  return stem + (ext || templateExt)
}

export function extensionOf(filename) {
  return splitExt(filename)[1]
}
