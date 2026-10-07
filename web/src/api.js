async function request(path, options) {
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json' },
    ...options,
  })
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

export function retryPending(id) {
  return request(`/api/pending/${id}/retry`, { method: 'POST' })
}

export function pendingFileUrl(id) {
  return `/api/pending/${id}/file`
}

export function fetchArchiveStatus() {
  return request('/api/archive/status')
}

export function triggerArchiveSync() {
  return request('/api/archive/sync', { method: 'POST' })
}

export function thumbnailUrl(id) {
  return `/thumbnail/${id}`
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

export function fetchOllamaModels() {
  return request('/api/ollama/tags')
}

export function browse(path) {
  const qs = path ? `?path=${encodeURIComponent(path)}` : ''
  return request(`/api/browse${qs}`)
}

export function browseArchive(path) {
  const qs = path ? `?path=${encodeURIComponent(path)}` : ''
  return request(`/api/archive/browse${qs}`)
}

export function archiveFileUrl(path, { download = false } = {}) {
  const qs = new URLSearchParams({ path })
  if (download) qs.set('download', '1')
  return `/api/archive/file?${qs.toString()}`
}
