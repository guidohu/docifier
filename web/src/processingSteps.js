// The steps a document goes through while it is processed, as the server
// names them (internal/timing): archive indexing uses the first five, the
// review queue the first eight, plus the ninth for a user who has scans
// made searchable. Each step keeps its colour everywhere — the
// per-file bars in the archive and both charts in Settings — and charts draw
// steps in this order, which keeps neighbouring colours tellable apart.
const steps = {
  fetch: { label: 'Fetch file', slot: 1, hint: 'Getting the file — a download for ownCloud' },
  render: { label: 'Render pages', slot: 2, hint: 'Turning pages into images and reading their text layer' },
  ocr: { label: 'OCR', slot: 3, hint: 'Reading scanned pages with the OCR engine' },
  embed: { label: 'Embedding', slot: 4, hint: 'The embedding model turning the text into a vector' },
  save: { label: 'Save', slot: 5, hint: 'Writing the result to the database' },
  retrieve: { label: 'Find similar', slot: 6, hint: 'Loading the index and finding similar documents' },
  analyze: { label: 'LLM: date & summary', slot: 7, hint: 'Language model call finding the date and writing the summary' },
  suggest: { label: 'LLM: name & folder', slot: 8, hint: 'Language model call naming the file (and the folder, for an empty archive)' },
  textlayer: { label: 'Text layer', slot: 9, hint: 'Making the scan searchable: reading the remaining pages and writing the text layer into the file' },
}

export function stepLabel(name) {
  return steps[name]?.label ?? name
}

export function stepHint(name) {
  return steps[name]?.hint ?? ''
}

export function stepColor(name) {
  const slot = steps[name]?.slot
  return slot ? `var(--step-${slot})` : 'var(--step-other)'
}

const slotOf = (s) => steps[s.name]?.slot ?? 99

// In drawing order.
export function inStepOrder(list) {
  return [...list].sort((a, b) => slotOf(a) - slotOf(b))
}

// Longest first.
export function longestFirst(list) {
  return [...list].sort((a, b) => b.ms - a.ms || slotOf(a) - slotOf(b))
}

// "420 ms", "9.8 s", "42 s", "3 min 20 s", "2 h 05 min".
export function formatDuration(ms) {
  if (ms == null || Number.isNaN(ms)) return ''
  if (ms < 1000) return `${Math.round(ms)} ms`
  const s = ms / 1000
  if (s < 10) return `${s.toFixed(1)} s`
  if (s < 60) return `${Math.round(s)} s`
  const total = Math.round(s)
  if (total < 3600) {
    const m = Math.floor(total / 60)
    const rest = total % 60
    return rest ? `${m} min ${rest} s` : `${m} min`
  }
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  return `${h} h ${String(m).padStart(2, '0')} min`
}
