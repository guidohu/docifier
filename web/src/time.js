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
