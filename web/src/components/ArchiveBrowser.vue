<script setup>
import { computed, onMounted, ref } from 'vue'
import { archiveFileUrl, browseArchive } from '../api.js'

const path = ref('')
const current = ref(null) // { path, parent, entries }
const loading = ref(false)
const error = ref('')
const previewEntry = ref(null)

const crumbs = computed(() => {
  const parts = (current.value?.path || '').split('/').filter(Boolean)
  const out = [{ name: 'Archive', path: '' }]
  let acc = ''
  for (const part of parts) {
    acc = acc ? `${acc}/${part}` : part
    out.push({ name: part, path: acc })
  }
  return out
})

function formatSize(bytes) {
  if (!bytes) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  let n = bytes
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024
    i++
  }
  return `${n.toFixed(i === 0 ? 0 : 1)} ${units[i]}`
}

function isPdf(entry) {
  return entry.name.toLowerCase().endsWith('.pdf')
}

async function go(nextPath) {
  loading.value = true
  error.value = ''
  try {
    current.value = await browseArchive(nextPath)
    path.value = current.value.path
  } catch (e) {
    error.value = e.message || 'Failed to browse archive.'
  } finally {
    loading.value = false
  }
}

function open(entry) {
  if (entry.isDir) {
    go(entry.path)
  }
}

function download(entry) {
  window.location.href = archiveFileUrl(entry.path, { download: true })
}

function view(entry) {
  previewEntry.value = entry
}

function closePreview() {
  previewEntry.value = null
}

defineExpose({ reload: () => go(path.value) })

onMounted(() => go(''))
</script>

<template>
  <div class="browser">
    <div class="crumbs">
      <template v-for="(c, i) in crumbs" :key="c.path">
        <button type="button" class="crumb" :disabled="i === crumbs.length - 1" @click="go(c.path)">
          {{ c.name }}
        </button>
        <span v-if="i < crumbs.length - 1" class="sep">/</span>
      </template>
    </div>

    <p v-if="error" class="load-error">{{ error }}</p>

    <div v-if="loading" class="card skeleton" />

    <div v-else-if="current" class="card list-card">
      <button
        v-if="current.parent !== undefined && current.path"
        type="button"
        class="row row-parent"
        @click="go(current.parent)"
      >
        <span class="icon">↑</span>
        <span class="name">..</span>
      </button>

      <button
        v-for="e in current.entries"
        :key="e.path"
        type="button"
        class="row"
        :class="{ 'row-dir': e.isDir }"
        @click="open(e)"
      >
        <span class="icon">{{ e.isDir ? '📁' : '📄' }}</span>
        <span class="name">{{ e.name }}</span>
        <span class="meta">
          <template v-if="e.isDir">{{ e.fileCount }} file{{ e.fileCount === 1 ? '' : 's' }} &middot; {{ formatSize(e.dirSize) }}</template>
          <template v-else>{{ formatSize(e.size) }}</template>
        </span>
        <span v-if="!e.isDir" class="actions" @click.stop>
          <button type="button" class="btn btn-sm" v-if="isPdf(e)" @click="view(e)">View</button>
          <button type="button" class="btn btn-sm" @click="download(e)">Download</button>
        </span>
      </button>

      <p v-if="current.entries.length === 0 && !current.parent" class="empty-note">
        This folder is empty.
      </p>
    </div>

    <Teleport to="body">
      <div v-if="previewEntry" class="overlay" @click.self="closePreview">
        <div class="preview-modal card">
          <div class="preview-header">
            <strong class="mono">{{ previewEntry.name }}</strong>
            <div class="preview-actions">
              <button type="button" class="btn btn-sm" @click="download(previewEntry)">Download</button>
              <button type="button" class="btn btn-sm" @click="closePreview">Close</button>
            </div>
          </div>
          <iframe class="preview-frame" :src="archiveFileUrl(previewEntry.path)" />
        </div>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.crumbs {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 0.2rem;
  margin-bottom: 0.9rem;
  font-size: 0.88rem;
}

.crumb {
  border: none;
  background: none;
  color: var(--accent);
  cursor: pointer;
  padding: 0.1rem 0.2rem;
  font: inherit;
}

.crumb:disabled {
  color: var(--text);
  font-weight: 650;
  cursor: default;
}

.sep {
  color: var(--text-faint);
}

.load-error {
  color: var(--danger);
  background: var(--danger-soft);
  border: 1px solid var(--danger-border);
  border-radius: var(--radius-sm);
  padding: 0.6rem 0.9rem;
  font-size: 0.88rem;
  margin-bottom: 1rem;
}

.skeleton {
  height: 220px;
  background: linear-gradient(90deg, var(--surface) 25%, var(--surface-muted) 37%, var(--surface) 63%);
  background-size: 400% 100%;
  animation: shimmer 1.4s ease infinite;
}

@keyframes shimmer {
  0% {
    background-position: 100% 50%;
  }
  100% {
    background-position: 0 50%;
  }
}

.list-card {
  padding: 0.4rem;
}

.row {
  display: flex;
  align-items: center;
  width: 100%;
  gap: 0.6rem;
  padding: 0.55rem 0.7rem;
  border: none;
  background: none;
  text-align: left;
  cursor: pointer;
  border-radius: var(--radius-sm);
  font-size: 0.88rem;
  color: var(--text);
}

.row:hover {
  background: var(--surface-muted);
}

.row-parent {
  color: var(--text-muted);
  cursor: pointer;
}

.row:not(.row-dir):not(.row-parent) {
  cursor: default;
}

.icon {
  flex-shrink: 0;
  width: 1.3em;
  text-align: center;
}

.name {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.meta {
  color: var(--text-muted);
  font-size: 0.78rem;
  flex-shrink: 0;
  white-space: nowrap;
}

.actions {
  display: flex;
  gap: 0.4rem;
  flex-shrink: 0;
  margin-left: 0.4rem;
}

.empty-note {
  padding: 0.8rem 0.7rem;
  color: var(--text-faint);
  font-size: 0.85rem;
}

.overlay {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.45);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 100;
  padding: 1.5rem;
}

.preview-modal {
  width: min(900px, 100%);
  height: min(85vh, 100%);
  display: flex;
  flex-direction: column;
  padding: 0.9rem;
}

.preview-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.8rem;
  margin-bottom: 0.7rem;
}

.preview-actions {
  display: flex;
  gap: 0.5rem;
  flex-shrink: 0;
}

.preview-frame {
  flex: 1;
  width: 100%;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface-muted);
}
</style>
