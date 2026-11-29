// What the header shows on every page: whether the engines that read
// documents are up, how many documents wait in the inbox, and whether the
// archive is being indexed. Polled while someone is logged in; pages that
// learn something sooner (the inbox, the archive page) push it in directly.
import { reactive } from 'vue'
import { fetchArchiveStatus, fetchSystem } from './api.js'

const empty = () => ({
  loaded: false,
  engines: { ollama: null, ocr: null },
  inbox: { pending: 0, processing: 0, errored: 0, rejected: 0 },
  index: null, // the archive status (see /api/archive/status), or null
})

export const statusState = reactive(empty())

let timer = null
let running = false

async function poll() {
  try {
    const sys = await fetchSystem()
    statusState.engines = { ollama: sys.ollama, ocr: sys.ocr }
    statusState.inbox = sys.inbox
  } catch {
    // Keep the last known state; the next poll tries again.
  }
  try {
    statusState.index = await fetchArchiveStatus()
  } catch {
    statusState.index = null
  }
  statusState.loaded = true
}

function schedule() {
  clearTimeout(timer)
  if (!running) return
  // Faster while something is moving, so progress looks alive.
  const busy = statusState.inbox.processing > 0 || statusState.index?.running || statusState.index?.scanning
  timer = setTimeout(async () => {
    await poll()
    schedule()
  }, busy ? 4000 : 15000)
}

export async function startStatus() {
  if (running) return
  running = true
  await poll()
  schedule()
}

export function stopStatus() {
  running = false
  clearTimeout(timer)
  Object.assign(statusState, empty())
}

// Refresh now (after an action that changes counts), then carry on.
export async function refreshStatus() {
  if (!running) return
  await poll()
  schedule()
}

export function setInboxCounts(counts) {
  statusState.inbox = { ...statusState.inbox, ...counts }
}

export function setIndexStatus(status) {
  if (status) statusState.index = status
}

// One word for the engines' state: 'ok', 'down' or 'unknown'.
export function enginesState() {
  const { ollama, ocr } = statusState.engines
  if (!ollama || !ocr) return 'unknown'
  return ollama.ok && ocr.ok ? 'ok' : 'down'
}
