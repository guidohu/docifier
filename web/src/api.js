// Called when the server says we are not logged in (the session ended, or
// the account was removed), so the app can send the user to the login page.
let onUnauthorized = () => {}
export function setUnauthorizedHandler(fn) {
  onUnauthorized = fn
}

// `ownAuth` is for the login/status calls themselves, where a 401 is an
// answer ("wrong password"), not a lost session.
async function request(path, options = {}, { ownAuth = false } = {}) {
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json' },
    credentials: 'same-origin',
    ...options,
  })
  if (res.status === 401 && !ownAuth) {
    onUnauthorized()
  }
  if (!res.ok) {
    let message = res.statusText
    try {
      const body = await res.json()
      if (body?.error) message = body.error
    } catch {
      // body wasn't JSON; fall back to statusText
    }
    throw new Error(message)
  }
  if (res.status === 204 || res.status === 202) return null
  return res.json()
}

export function fetchPending() {
  return request('/api/pending')
}

export function acceptPending(id, dir, filename) {
  return request(`/api/pending/${id}/accept`, {
    method: 'POST',
    body: JSON.stringify({ dir, filename }),
  })
}

export function rejectPending(id) {
  return request(`/api/pending/${id}/reject`, { method: 'POST' })
}

// Deletes the document from the inbox folder for good (a bad scan, say) and
// drops it from the queue.
export function deletePending(id) {
  return request(`/api/pending/${id}`, { method: 'DELETE' })
}

// Deletes every document under “Not filed” the same way. Resolves to
// { deleted, failed, error }.
export function deleteRejectedPending() {
  return request('/api/pending/delete-rejected', { method: 'POST' })
}

// Documents docifier moved into the archive, newest first; q keeps those
// matching every word of it (name, destination, type, date or summary).
export function fetchAccepted(limit = 10, { q = '', offset = 0 } = {}) {
  const qs = new URLSearchParams({ limit: String(limit) })
  if (q.trim()) qs.set('q', q.trim())
  if (offset) qs.set('offset', String(offset))
  return request(`/api/accepted?${qs.toString()}`)
}

// Moves an accepted document back to the upload folder, under the name it
// arrived with, and puts it back in the review queue.
export function undoAccepted(id) {
  return request(`/api/pending/${id}/undo`, { method: 'POST' })
}

export function retryPending(id) {
  return request(`/api/pending/${id}/retry`, { method: 'POST' })
}

export function pendingFileUrl(id) {
  return `/api/pending/${id}/file`
}

// The document as one image per page, for phones: their browsers show a PDF
// in an iframe as a blank box or only its first page.
export function fetchPendingPages(id) {
  return request(`/api/pending/${id}/pages`)
}

// page is 1-based. thumb asks for a small image (for the row of page
// thumbnails); v is the document's version from fetchPendingPages, so an
// edited document's pages aren't taken from the browser's cache.
export function pendingPageUrl(id, page, { thumb = false, v = '' } = {}) {
  const qs = new URLSearchParams()
  if (thumb) qs.set('size', 'thumb')
  if (v) qs.set('v', v)
  const q = qs.toString()
  return `/api/pending/${id}/pages/${page}${q ? '?' + q : ''}`
}

// Deletes pages (1-based) from a document in the inbox; its suggestion stays.
export function deletePendingPages(id, pages) {
  return request(`/api/pending/${id}/delete-pages`, { method: 'POST', body: JSON.stringify({ pages }) })
}

// Turns pages (1-based) of a document in the inbox clockwise by degrees (90,
// 180, 270; -90 for counterclockwise); its suggestion stays.
export function rotatePendingPages(id, pages, degrees) {
  return request(`/api/pending/${id}/rotate-pages`, { method: 'POST', body: JSON.stringify({ pages, degrees }) })
}

// Cuts a document in the inbox in two before page at (1-based): the pages
// from there on become a new document next to it. Both are read again.
// Resolves to { id, newId, path }.
export function splitPending(id, at) {
  return request(`/api/pending/${id}/split`, { method: 'POST', body: JSON.stringify({ at }) })
}

// Joins documents into the first of them, their pages in the order given; it
// is then read again. Resolves to { id, failed, error }.
export function combinePending(ids) {
  return request('/api/pending/combine', { method: 'POST', body: JSON.stringify({ ids }) })
}

// Adds PDFs (File objects) to the inbox folder called folder ('' for the
// first), where they are read like any scan. onProgress gets the fraction
// sent so far (0–1). Resolves to { files: [{ name, path, error }] }, one per
// file: some may have been added and others not.
export function uploadDocuments(files, { folder = '', onProgress = () => {} } = {}) {
  const form = new FormData()
  for (const f of files) form.append('file', f, f.name)
  const qs = folder ? `?folder=${encodeURIComponent(folder)}` : ''
  // XMLHttpRequest rather than fetch: only it reports upload progress.
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open('POST', `/api/pending/upload${qs}`)
    xhr.withCredentials = true
    xhr.responseType = 'json'
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable) onProgress(e.loaded / e.total)
    }
    xhr.onload = () => {
      if (xhr.status === 401) onUnauthorized()
      if (xhr.status >= 200 && xhr.status < 300) resolve(xhr.response)
      else reject(new Error(xhr.response?.error || xhr.statusText || `Upload failed (${xhr.status})`))
    }
    xhr.onerror = () => reject(new Error("The documents couldn't be sent — is the server reachable?"))
    xhr.send(form)
  })
}

export function reprocessAllPending() {
  return request('/api/pending/reprocess-all', { method: 'POST' })
}

export function fetchArchiveStatus() {
  return request('/api/archive/status')
}

export function triggerArchiveSync() {
  return request('/api/archive/sync', { method: 'POST' })
}

// Lists the archive again to update how many documents are indexed.
export function scanArchive() {
  return request('/api/archive/scan', { method: 'POST' })
}

// Starts indexing: mode "missing" adds what is not indexed yet, "full" reads
// every document again.
export function indexArchive(mode) {
  return request('/api/archive/index', { method: 'POST', body: JSON.stringify({ mode }) })
}

// action: "pause" | "resume" | "stop"
export function controlArchiveIndexing(action) {
  return request(`/api/archive/${action}`, { method: 'POST' })
}

// Deletes the whole index and starts indexing the archive again from scratch.
export function purgeIndex() {
  return request('/api/archive/purge', { method: 'POST' })
}

// v changes after the document was edited, so the browser doesn't show the
// thumbnail it has cached from before.
export function thumbnailUrl(id, v = 0) {
  return `/thumbnail/${id}${v ? `?v=${v}` : ''}`
}

export function fetchSettings() {
  return request('/api/settings')
}

export function saveSettings(settings) {
  return request('/api/settings', {
    method: 'PUT',
    body: JSON.stringify(settings),
  })
}

// How suggested filenames are dated: { dateMode: 'auto' | 'always' | 'never',
// dateFormat: '' (as in the folder) | 'YYYY-MM-DD' | ..., formats: [...] }.
export function fetchNaming() {
  return request('/api/settings/naming')
}

export function saveNaming({ dateMode, dateFormat }) {
  return request('/api/settings/naming', {
    method: 'PUT',
    body: JSON.stringify({ dateMode, dateFormat }),
  })
}

// Turns on or off whether scans arriving in the inbox get an invisible OCR
// text layer written into the file. Returns the settings.
export function saveTextLayer(enabled) {
  return request('/api/settings/text-layer', {
    method: 'PUT',
    body: JSON.stringify({ enabled }),
  })
}

// Gives one of the user's SMB scanner folders a new password and returns
// its login with the password (shown once).
export function resetSmbPassword(account) {
  return request(`/api/smb/${encodeURIComponent(account)}/password`, { method: 'POST' })
}

export function fetchOllamaModels() {
  return request('/api/ollama/tags')
}

// Lists subfolders for the folder picker: on the server (kind "local", path
// absolute) or in ownCloud (kind "owncloud", path relative to the WebDAV URL,
// using the connection from the form).
export function browse({ kind, path, owncloud }) {
  return request('/api/browse', {
    method: 'POST',
    body: JSON.stringify({ kind, path: path ?? '', owncloud: owncloud ?? {} }),
  })
}

// Creates a folder called name inside path, on the server or in ownCloud
// (like browse), and returns { path } of the new folder.
export function makeFolder({ kind, path, name, owncloud }) {
  return request('/api/browse/mkdir', {
    method: 'POST',
    body: JSON.stringify({ kind, path: path ?? '', name, owncloud: owncloud ?? {} }),
  })
}

export function login(username, password) {
  return request('/api/login', { method: 'POST', body: JSON.stringify({ username, password }) }, { ownAuth: true })
}

export function logout() {
  return request('/api/logout', { method: 'POST' }, { ownAuth: true })
}

export function fetchMe() {
  return request('/api/me', {}, { ownAuth: true })
}

export function fetchAuthStatus() {
  return request('/api/auth-status', {}, { ownAuth: true })
}

// Hashes a password on the server, for the configuration file.
export function hashPassword(password) {
  return request('/api/password-hash', { method: 'POST', body: JSON.stringify({ password }) }, { ownAuth: true })
}

export function browseArchive(path, { stats = true } = {}) {
  const qs = new URLSearchParams()
  if (path) qs.set('path', path)
  if (!stats) qs.set('stats', '0')
  const q = qs.toString()
  return request(`/api/archive/browse${q ? '?' + q : ''}`)
}

export function archiveFileUrl(path, { download = false } = {}) {
  const qs = new URLSearchParams({ path })
  if (download) qs.set('download', '1')
  return `/api/archive/file?${qs.toString()}`
}

// How long processing took, step by step: { index, review }, each with
// files, totalMs, pages, ocrPages, steps [{ name, ms }] and since; and how
// often suggestions were kept: quality { decisions, folderKept,
// filenameKept, bothKept, since, months [{ month, ...the same counts }] }.
export function fetchStats() {
  return request('/api/stats')
}

// Clears the timings only; suggestion quality stays.
export function clearStats() {
  return request('/api/stats', { method: 'DELETE' })
}

// The shared engines' status (language model server, OCR) and the user's
// inbox counts, for the header.
export function fetchSystem() {
  return request('/api/system')
}
