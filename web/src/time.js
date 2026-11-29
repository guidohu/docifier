// Formatting of the times the server sends (RFC 3339), in the browser's
// time zone.

function parse(iso) {
  const d = iso ? new Date(iso) : null
  return d && !Number.isNaN(d.getTime()) ? d : null
}

// "28 Nov 2026, 14:05" — or the input as it is if it isn't a time.
export function formatDateTime(iso) {
  const d = parse(iso)
  if (!d) return iso ?? ''
  return d.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })
}

export function formatTime(iso) {
  const d = parse(iso)
  return d ? d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' }) : ''
}

function dayStart(d) {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
}

// A key and a heading for the day of a time: "Today", "Yesterday",
// "Monday" (within the last week), else the date.
export function day(iso) {
  const d = parse(iso)
  if (!d) return { key: '', label: 'Earlier' }
  const key = String(dayStart(d))
  const daysAgo = Math.round((dayStart(new Date()) - dayStart(d)) / 86400000)
  let label
  if (daysAgo === 0) label = 'Today'
  else if (daysAgo === 1) label = 'Yesterday'
  else if (daysAgo > 1 && daysAgo < 7) label = d.toLocaleDateString(undefined, { weekday: 'long' })
  else label = d.toLocaleDateString(undefined, { dateStyle: 'long' })
  return { key, label }
}

// A document date as docifier stores it ("2025-03-25", or just "2025-03")
// written for people: "25 Mar 2025". Anything else is shown as it is.
export function formatDocDate(s) {
  const m = /^(\d{4})-(\d{2})(?:-(\d{2}))?$/.exec(s ?? '')
  if (!m) return s ?? ''
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3] ?? 1))
  if (Number.isNaN(d.getTime())) return s
  return m[3]
    ? d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })
    : d.toLocaleDateString(undefined, { month: 'short', year: 'numeric' })
}

// "just now", "5 min ago", "3 h ago", "yesterday", else the date. Takes
// RFC 3339 or "2006-01-02 15:04:05" (local time).
export function ago(s) {
  const d = s ? new Date(s.includes('T') ? s : s.replace(' ', 'T')) : null
  if (!d || Number.isNaN(d.getTime())) return ''
  const sec = (Date.now() - d.getTime()) / 1000
  if (sec < 60) return 'just now'
  if (sec < 3600) return `${Math.floor(sec / 60)} min ago`
  if (sec < 86400) return `${Math.floor(sec / 3600)} h ago`
  if (sec < 172800) return 'yesterday'
  return d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' })
}
