<script setup>
import { computed, nextTick, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { archiveFileUrl, browseArchive } from '../api.js'
import { formatDuration, longestFirst, stepColor, stepLabel } from '../processingSteps.js'
import { formatDateTime } from '../time.js'
import Icon from './Icon.vue'
import { archiveNames, hasSeveralArchives } from '../archivePath.js'
import { settingsState } from '../settingsStore.js'
import StepBar from './StepBar.vue'

const route = useRoute()
const router = useRouter()

const path = ref('')
const current = ref(null) // { path, parent, entries }
const loading = ref(false)
const error = ref('')
const previewEntry = ref(null)
const highlight = ref('') // a file shown by reveal()
const notice = ref('')
const root = ref(null)

// "Stats": under each file, when it was last indexed and how long each step
// took — for files indexed since docifier records that. Remembered in this
// browser only.
const statsKey = 'docifier.archive.stats'
function readStatsPref() {
  try {
    return localStorage.getItem(statsKey) === '1'
  } catch {
    return false
  }
}
const showStats = ref(readStatsPref())
function toggleStats() {
  showStats.value = !showStats.value
  try {
    localStorage.setItem(statsKey, showStats.value ? '1' : '0')
  } catch {
    // Not remembered; it still works for now.
  }
}

const hasFiles = computed(() => !!current.value?.entries.some((e) => !e.isDir))
const hasTimings = computed(() => !!current.value?.entries.some((e) => e.stats))

function pagesNote(st) {
  if (!st.pages) return ''
  const pages = `${st.pages} page${st.pages === 1 ? '' : 's'}`
  if (!st.ocrPages) return `${pages}, text layer`
  return st.ocrPages === st.pages ? `${pages}, all by OCR` : `${pages}, ${st.ocrPages} by OCR`
}

// With several archives the top of the tree lists them ("All archives");
// with one, the top is that archive, shown under its name.
const several = computed(() => hasSeveralArchives())
const isArchiveEntry = (e) => several.value && e.isDir && !e.path.includes('/') && archiveNames().includes(e.name)

const crumbs = computed(() => {
  const parts = (current.value?.path || '').split('/').filter(Boolean)
  const out = [{ name: several.value ? 'All archives' : settingsState.archives[0]?.name || 'Archive', path: '' }]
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

// The folder being browsed is kept in the address (?folder=), so reloading
// the page comes back to it.
function rememberFolder(p) {
  if ((route.query.folder ?? '') === p) return
  router.replace({ query: { ...route.query, folder: p || undefined } })
}

async function go(nextPath) {
  loading.value = true
  error.value = ''
  highlight.value = ''
  notice.value = ''
  filter.value = ''
  try {
    current.value = await browseArchive(nextPath)
    path.value = current.value.path
    rememberFolder(path.value)
  } catch (e) {
    error.value = e.message || 'Failed to browse archive.'
  } finally {
    loading.value = false
  }
}

// Fetches the folder being shown again, in place: no loading state, and the
// folder, scroll position, marked file and open preview all stay. Used to
// keep the index dots current while indexing runs.
async function refresh() {
  if (loading.value || !current.value) return
  const shown = path.value
  try {
    const next = await browseArchive(shown)
    if (!loading.value && path.value === shown) current.value = next
  } catch {
    // Keep showing what we have; the next refresh may work.
  }
}

const hasIndexInfo = computed(() => !!current.value?.entries.some((e) => e.index))

// The icon for how much of an entry is indexed: a tick when all of it, a
// spinner only while a document is being read right now (the file itself, or
// one anywhere inside the folder), an orange dot when something is still left
// to index but nothing in it is being read at the moment.
const indexIcons = { indexed: 'check', partial: 'circle', processing: 'spinner', none: 'circle' }

function indexTitle(e) {
  if (!e.isDir) {
    if (e.index === 'processing') return 'Being indexed right now'
    if (e.index === 'none') return 'Not indexed yet'
    return e.nameOnly ? 'Indexed by its name only — no text could be read' : 'Indexed'
  }
  const n = e.totalFiles
  if (e.index === 'processing' && !n) return 'Being indexed right now'
  const files = `${n} file${n === 1 ? '' : 's'}`
  if (e.index === 'indexed') return n === 1 ? 'Its file is indexed' : `All ${files} indexed`
  const counts = e.indexedFiles ? `${e.indexedFiles} of ${files} indexed` : `None of its ${files} indexed yet`
  return e.index === 'processing' ? `Being indexed right now — ${counts.charAt(0).toLowerCase()}${counts.slice(1)}` : counts
}

// Like a file manager: a folder opens, a PDF is shown, anything else is
// downloaded.
function open(entry) {
  if (entry.isDir) go(entry.path)
  else if (isPdf(entry)) view(entry)
  else download(entry)
}

// Narrows the folder being shown by name.
const filter = ref('')
const entries = computed(() => {
  const q = filter.value.trim().toLowerCase()
  const list = current.value?.entries ?? []
  return q ? list.filter((e) => e.name.toLowerCase().includes(q)) : list
})

function download(entry) {
  window.location.href = archiveFileUrl(entry.path, { download: true })
}

function view(entry) {
  previewEntry.value = entry
}

function closePreview() {
  previewEntry.value = null
}

// Opens the folder a file is in and marks the file, or tells that it is no
// longer there (moved or renamed outside docifier); with preview, a PDF is
// also shown.
async function reveal(filePath, { preview = false } = {}) {
  const i = filePath.lastIndexOf('/')
  await go(i < 0 ? '' : filePath.slice(0, i))
  if (error.value) return
  const entry = current.value?.entries.find((e) => e.path === filePath)
  if (!entry) {
    notice.value = `${filePath} is no longer in this folder — it may have been moved or renamed.`
    return
  }
  highlight.value = filePath
  await nextTick()
  root.value?.querySelector('.row-highlight')?.scrollIntoView({ block: 'center', behavior: 'smooth' })
  if (preview && isPdf(entry)) view(entry)
}

defineExpose({ reload: () => go(path.value), refresh, reveal })

onMounted(async () => {
  const start = typeof route.query.folder === 'string' ? route.query.folder : ''
  await go(start)
  if (error.value && start) await go('') // the remembered folder is gone
})
</script>

<template>
  <div ref="root" class="browser">
    <div class="toolbar">
      <div class="crumbs">
        <template v-for="(c, i) in crumbs" :key="c.path">
          <button type="button" class="crumb" :disabled="i === crumbs.length - 1" @click="go(c.path)">
            {{ c.name }}
          </button>
          <span v-if="i < crumbs.length - 1" class="sep">/</span>
        </template>
      </div>
      <input
        v-if="current && current.entries.length > 8"
        v-model="filter"
        type="search"
        class="filter"
        placeholder="Filter this folder…"
        aria-label="Filter this folder by name"
      />
      <button
        v-if="hasIndexInfo"
        type="button"
        class="btn btn-sm stats-toggle"
        :class="{ 'btn-primary': showStats }"
        :aria-pressed="showStats"
        title="Show when each file was indexed and how long each step took"
        @click="toggleStats"
      >
        <Icon name="chart" :size="14" /> Stats
      </button>
    </div>

    <p v-if="error" class="alert alert-danger"><Icon name="alert" /><span class="alert-body">{{ error }}</span></p>
    <p v-if="notice" class="alert alert-warning"><Icon name="info" /><span class="alert-body">{{ notice }}</span></p>

    <p v-if="showStats && hasIndexInfo && hasFiles && !hasTimings && !loading" class="stats-note">
      No timings for the files in this folder yet. They are recorded from now on, whenever a file is indexed.
    </p>

    <p v-if="hasIndexInfo && !loading" class="legend" aria-hidden="true">
      <span class="state state-indexed"><Icon name="check" :size="14" /> Indexed</span>
      <span class="state state-processing"><Icon name="spinner" :size="14" /> Being read now</span>
      <span class="state state-none"><Icon name="circle" :size="14" /> Not indexed yet</span>
    </p>

    <div v-if="loading" class="skeleton" style="height: 220px" />

    <div v-else-if="current" class="card list-card">
      <button
        v-if="current.parent !== undefined && current.path"
        type="button"
        class="row row-parent"
        @click="go(current.parent)"
      >
        <span class="state" aria-hidden="true" />
        <Icon class="kind" name="up" />
        <span class="name">Up one level</span>
      </button>

      <template v-for="e in entries" :key="e.path">
        <button
          type="button"
          class="row"
          :class="{ 'row-dir': e.isDir, 'row-highlight': e.path === highlight }"
          @click="open(e)"
        >
          <span
            v-if="e.index"
            class="state"
            :class="'state-' + e.index"
            role="img"
            :title="indexTitle(e)"
            :aria-label="indexTitle(e)"
          ><Icon :name="indexIcons[e.index]" :size="14" :spin="e.index === 'processing'" /></span>
          <span v-else class="state" aria-hidden="true" />
          <Icon class="kind" :name="isArchiveEntry(e) ? 'archive' : e.isDir ? 'folder' : 'file'" />
          <span class="name">{{ e.name }}</span>
          <span class="meta">
            <template v-if="e.isDir">{{ e.fileCount }} file{{ e.fileCount === 1 ? '' : 's' }} &middot; {{ formatSize(e.dirSize) }}</template>
            <template v-else>{{ formatSize(e.size) }}</template>
          </span>
          <span v-if="!e.isDir" class="actions" @click.stop>
            <button type="button" class="btn btn-ghost btn-sm btn-icon" :aria-label="`Download ${e.name}`" title="Download" @click="download(e)"><Icon name="download" /></button>
          </span>
        </button>
        <div v-if="showStats && e.stats" class="timing" :class="{ 'row-highlight-tail': e.path === highlight }">
          <StepBar :steps="e.stats.steps" />
          <span class="timing-sum">
            <strong>{{ formatDuration(e.stats.totalMs) }}</strong>
            &middot; indexed {{ formatDateTime(e.stats.startedAt) }}
            <template v-if="pagesNote(e.stats)">&middot; {{ pagesNote(e.stats) }}</template>
          </span>
          <span class="timing-steps">
            <span v-for="s in longestFirst(e.stats.steps)" :key="s.name" class="timing-step">
              <span class="swatch" :style="{ background: stepColor(s.name) }" />{{ stepLabel(s.name) }}
              {{ formatDuration(s.ms) }}
            </span>
          </span>
        </div>
      </template>

      <p v-if="entries.length === 0" class="empty-note">
        {{ filter.trim() ? `Nothing here matches “${filter.trim()}”.` : 'This folder is empty.' }}
      </p>
    </div>

    <Teleport to="body">
      <div v-if="previewEntry" class="modal-overlay" @click.self="closePreview">
        <div class="modal modal-wide" role="dialog" aria-modal="true" :aria-label="previewEntry.name" tabindex="-1" @keydown.esc="closePreview">
          <div class="modal-header">
            <h2 class="mono">{{ previewEntry.name }}</h2>
            <div class="page-actions">
              <button type="button" class="btn btn-sm" @click="download(previewEntry)"><Icon name="download" /> Download</button>
              <button type="button" class="btn btn-sm" @click="closePreview">Close</button>
            </div>
          </div>
          <iframe class="modal-frame" :src="archiveFileUrl(previewEntry.path)" :title="previewEntry.name" />
        </div>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.toolbar {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 0.6rem;
  margin-bottom: 0.9rem;
}

.filter {
  width: 220px;
  min-height: 1.8rem;
  font-size: 0.82rem;
  margin-left: auto;
}

.crumbs {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 0.2rem;
  font-size: 0.88rem;
}

.stats-toggle {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 0.35rem;
}

.stats-note {
  color: var(--text-muted);
  font-size: 0.82rem;
  margin: -0.4rem 0 0.7rem;
}

.timing {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.25rem 0.9rem;
  /* Lined up under the file name: state, icon and their gaps. */
  padding: 0 0.7rem 0.6rem calc(0.7rem + 14px + 16px + 1.2rem);
  margin-top: -0.3rem;
  font-size: 0.76rem;
  color: var(--text-muted);
}

.timing-sum strong {
  color: var(--text);
  font-weight: 600;
}

.timing-steps {
  display: flex;
  flex-wrap: wrap;
  gap: 0.15rem 0.75rem;
}

.timing-step {
  white-space: nowrap;
}

.timing .swatch {
  display: inline-block;
  width: 8px;
  height: 8px;
  border-radius: 2px;
  margin-right: 0.3rem;
}

.row-highlight-tail {
  background: var(--accent-soft);
  box-shadow: inset 3px 0 0 var(--accent);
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

.state {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 14px;
  height: 14px;
}

.state-indexed {
  color: var(--index-done);
}

.state-processing {
  color: var(--index-busy);
}

.state-partial,
.state-none {
  color: var(--index-todo);
}

.row-dir .name {
  font-weight: 560;
}

.kind {
  color: var(--text-muted);
}

.row-dir .kind {
  color: var(--accent);
}

.legend {
  display: flex;
  flex-wrap: wrap;
  gap: 0.3rem 1.1rem;
  margin: -0.4rem 0 0.7rem;
  color: var(--text-muted);
  font-size: 0.78rem;
}

.legend > .state {
  width: auto;
  gap: 0.35rem;
  color: var(--text-muted);
}

.legend .state-indexed :deep(svg) {
  color: var(--index-done);
}

.legend .state-processing :deep(svg) {
  color: var(--index-busy);
}

.legend .state-none :deep(svg) {
  color: var(--index-todo);
}

.row-highlight,
.row-highlight:hover {
  background: var(--accent-soft);
  box-shadow: inset 3px 0 0 var(--accent);
}


.row-parent {
  color: var(--text-muted);
  cursor: pointer;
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





</style>
