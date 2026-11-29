// Paths in a user's archive. With one archive folder a path is relative to
// it ("Finance/a.pdf"); with several, the first part names the archive
// folder it is in ("Family/Finance/a.pdf", see storage.Union).
import { settingsState } from './settingsStore.js'

export function archiveNames() {
  return settingsState.archives.map((a) => a.name).filter(Boolean)
}

export function hasSeveralArchives() {
  return settingsState.archives.length > 1
}

function clean(p) {
  const s = (p ?? '').trim().replace(/^\/+|\/+$/g, '')
  return s === '.' ? '' : s
}

// Splits a path into the archive folder it is in ('' with a single archive,
// or when the first part names none of them) and the rest.
export function splitArchivePath(p) {
  const s = clean(p)
  if (!hasSeveralArchives()) return { archive: '', rest: s }
  const i = s.indexOf('/')
  const first = i < 0 ? s : s.slice(0, i)
  if (!archiveNames().includes(first)) return { archive: '', rest: s }
  return { archive: first, rest: i < 0 ? '' : s.slice(i + 1) }
}

export function joinArchivePath(archive, rest) {
  return [clean(archive), clean(rest)].filter(Boolean).join('/')
}
