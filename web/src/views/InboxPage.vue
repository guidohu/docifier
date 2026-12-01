<script setup>
// The inbox: new documents on the left, the selected one in the middle, and
// where it goes on the right — like a mail client. Accept files it and moves
// on to the next; every step can be undone.
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import DecisionPanel from '../components/DecisionPanel.vue'
import ArchivePath from '../components/ArchivePath.vue'
import Icon from '../components/Icon.vue'
import SetupChecklist from '../components/SetupChecklist.vue'
import { settingsState } from '../settingsStore.js'
import { refreshStatus, setInboxCounts, statusState } from '../statusStore.js'
import { confirmDialog, toast, ui } from '../ui.js'
import { ago } from '../time.js'
import { deletePending, deleteRejectedPending, fetchPending, pendingFileUrl, rejectPending, reprocessAllPending, retryPending, thumbnailUrl, undoAccepted } from '../api.js'

const processing = ref([])
const pending = ref([])
const errored = ref([])
const rejected = ref([])
const loading = ref(true)
const loadError = ref('')
const view = ref('review') // review | rejected
const selectedId = ref(null)
const mobileDetail = ref(false) // on a phone: the detail replaces the list
const docModal = ref(false) // the document, on screens too narrow for its own column
const busyIds = ref(new Set())
const panel = ref(null)
const listEl = ref(null)
let timer = null

const stageLabels = {
  extract: 'Reading the text',
  embed: 'Comparing with your archive',
  catalog: 'Loading your archive',
  analyze: 'Finding the date and summary',
  suggest: 'Suggesting where it goes',
  textlayer: 'Making the PDF searchable',
}

// The list in the order it is shown, so ↑/↓ follow what the eye sees.
const ordered = computed(() =>
  view.value === 'rejected'
    ? rejected.value.map((it) => ({ ...it, kind: 'rejected' }))
    : [
        ...pending.value.map((it) => ({ ...it, kind: 'pending' })),
        ...processing.value.map((it) => ({ ...it, kind: 'processing' })),
        ...errored.value.map((it) => ({ ...it, kind: 'error' })),
      ],
)

const groups = computed(() => {
  if (view.value === 'rejected') return [{ key: 'rejected', label: '', items: ordered.value }]
  const g = (kind, label) => ({ key: kind, label, items: ordered.value.filter((i) => i.kind === kind) })
  return [g('pending', 'Ready for review'), g('processing', 'Being read'), g('error', "Couldn't be read")].filter((x) => x.items.length)
})

const selected = computed(() => ordered.value.find((i) => i.id === selectedId.value) ?? null)

// Keep a valid selection: the first document when nothing (or something no
// longer listed) is selected.
watch(
  ordered,
  (list) => {
    if (!list.some((i) => i.id === selectedId.value)) selectedId.value = list[0]?.id ?? null
  },
  { immediate: true },
)

function fileName(p) {
  return (p ?? '').split(/[\\/]/).pop()
}


async function load() {
  try {
    const data = await fetchPending()
    processing.value = data.processing ?? []
    pending.value = data.pending ?? []
    errored.value = data.errored ?? []
    rejected.value = [...(data.rejected ?? [])].reverse()
    loadError.value = ''
    setInboxCounts({
      pending: pending.value.length,
      processing: processing.value.length,
      errored: errored.value.length,
      rejected: rejected.value.length,
    })
  } catch (e) {
    loadError.value = e.message || "Couldn't load the inbox."
  } finally {
    loading.value = false
    reschedule()
  }
}

// Faster while documents are being read, so progress feels live.
function reschedule() {
  clearTimeout(timer)
  timer = setTimeout(load, processing.value.length > 0 ? 2000 : 8000)
}

function select(id, { openDetail = true } = {}) {
  selectedId.value = id
  if (openDetail) mobileDetail.value = true
}

async function scrollSelectedIntoView() {
  await nextTick()
  listEl.value?.querySelector('.row.selected')?.scrollIntoView({ block: 'nearest' })
}

function move(delta) {
  const list = ordered.value
  if (!list.length) return
  const i = list.findIndex((x) => x.id === selectedId.value)
  const next = list[Math.min(list.length - 1, Math.max(0, (i < 0 ? 0 : i) + delta))]
  select(next.id, { openDetail: false })
  scrollSelectedIntoView()
}

// After filing or setting aside the selected one, go on with the next.
function selectNextAfter(id) {
  const list = ordered.value
  const i = list.findIndex((x) => x.id === id)
  const rest = list.filter((x) => x.id !== id)
  selectedId.value = (rest[i] ?? rest[i - 1] ?? null)?.id ?? null
  if (!selectedId.value) mobileDetail.value = false
}

function onAccepted({ id, dir, filename }) {
  selectNextAfter(id)
  pending.value = pending.value.filter((p) => p.id !== id)
  setInboxCounts({ pending: pending.value.length })
  toast(`Filed as ${filename}${dir ? ` in ${dir}` : ''}`, {
    tone: 'success',
    action: { label: 'Undo', run: () => undo(id) },
  })
  load()
}

async function undo(id) {
  try {
    await undoAccepted(id)
    view.value = 'review'
    await load()
    selectedId.value = id
    toast('Moved back to your inbox.', { tone: 'info' })
    refreshStatus()
  } catch (e) {
    toast(e.message || "Couldn't undo.", { tone: 'error' })
  }
}

function onRejected(id) {
  selectNextAfter(id)
  toast('Not filed — it stays in your inbox folder. Find it under “Not filed”.', { tone: 'info' })
  load()
}

async function withBusy(id, fn) {
  busyIds.value = new Set([...busyIds.value, id])
  try {
    await fn()
  } finally {
    const s = new Set(busyIds.value)
    s.delete(id)
    busyIds.value = s
  }
}

function retry(item) {
  return withBusy(item.id, async () => {
    try {
      await retryPending(item.id)
      if (item.kind === 'rejected') toast('Reading it again — it will be back under “To review”.', { tone: 'info' })
      await load()
    } catch (e) {
      toast(e.message || "Couldn't start it again.", { tone: 'error' })
    }
  })
}

function dismiss(item) {
  return withBusy(item.id, async () => {
    try {
      await rejectPending(item.id)
      selectNextAfter(item.id)
      await load()
    } catch (e) {
      toast(e.message || "Couldn't set it aside.", { tone: 'error' })
    }
  })
}

// Deletes a document that shouldn't be filed at all — scanned with the wrong
// settings, unreadable, a blank page — from the inbox folder, after asking.
async function remove(item) {
  const ok = await confirmDialog({
    title: `Delete ${fileName(item.sourcePath)}?`,
    message: 'The file is deleted from your inbox folder and removed from this list.',
    details: ["This can't be undone.", 'To keep the file but not file it, use “Don’t file” instead.'],
    confirmLabel: 'Delete',
    danger: true,
  })
  if (!ok) return
  return withBusy(item.id, async () => {
    try {
      await deletePending(item.id)
      selectNextAfter(item.id)
      await load()
      toast('Deleted.', { tone: 'info' })
    } catch (e) {
      toast(e.message || "Couldn't delete it.", { tone: 'error' })
    }
  })
}

const deletingAll = ref(false)
async function deleteAllRejected() {
  const count = rejected.value.length
  const ok = await confirmDialog({
    title: `Delete ${count === 1 ? 'the document' : `all ${count} documents`} under “Not filed”?`,
    message: `${count === 1 ? 'The file is' : 'The files are'} deleted from your inbox folder and removed from this list.`,
    details: ["This can't be undone.", 'Documents waiting under “To review” are left alone.'],
    confirmLabel: 'Delete all',
    danger: true,
  })
  if (!ok) return
  deletingAll.value = true
  try {
    const res = await deleteRejectedPending()
    if (res?.failed) {
      toast(`${res.failed} couldn't be deleted: ${res.error}`, { tone: 'error' })
    } else {
      toast(`Deleted ${res?.deleted ?? count} document${(res?.deleted ?? count) === 1 ? '' : 's'}.`, { tone: 'info' })
    }
    await load()
  } catch (e) {
    toast(e.message || "Couldn't delete them.", { tone: 'error' })
  } finally {
    deletingAll.value = false
  }
}

const reprocessingAll = ref(false)
async function reprocessAll() {
  const count = pending.value.length + errored.value.length
  const ok = await confirmDialog({
    title: `Suggest again for ${count} document${count === 1 ? '' : 's'}?`,
    message: 'Every document waiting here is read again and gets a fresh suggestion, one after another.',
    details: ['Changes you made in the fields are lost.', 'Documents under “Not filed” are left alone.'],
    confirmLabel: 'Suggest again',
  })
  if (!ok) return
  reprocessingAll.value = true
  try {
    const res = await reprocessAllPending()
    if (res?.skipped) toast(`${res.skipped} document${res.skipped === 1 ? ' was' : 's were'} skipped because the file no longer exists.`, { tone: 'info' })
    await load()
  } catch (e) {
    toast(e.message || "Couldn't start.", { tone: 'error' })
  } finally {
    reprocessingAll.value = false
  }
}

// --- keyboard ---

function typingIn(el) {
  return el && (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA' || el.tagName === 'SELECT' || el.isContentEditable)
}

function onKey(e) {
  if (ui.dialog || e.defaultPrevented) return
  if (document.querySelector('.modal-overlay')) return
  if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
    if (selected.value?.kind === 'pending') {
      e.preventDefault()
      panel.value?.accept()
    }
    return
  }
  if (typingIn(e.target) || e.metaKey || e.ctrlKey || e.altKey) return
  if (e.key === 'ArrowDown' || e.key === 'j') {
    e.preventDefault()
    move(1)
  } else if (e.key === 'ArrowUp' || e.key === 'k') {
    e.preventDefault()
    move(-1)
  }
}

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)

// --- setup and health ---

const noFolders = computed(() => settingsState.uploads.length === 0 || settingsState.archives.length === 0)

const enginesProblem = computed(() => {
  const { ollama, ocr } = statusState.engines
  const errs = [ollama && !ollama.ok && ollama.error, ocr && !ocr.ok && ocr.error].filter(Boolean)
  return errs.join(' · ')
})

const indexNote = computed(() => {
  const s = statusState.index
  // With the engines down, that is the one thing worth saying.
  if (!s || enginesProblem.value) return null
  if (s.running && s.total) return { tone: 'info', pct: Math.round((s.done / s.total) * 100) }
  if (!s.running && !s.catalogCount) return { tone: 'warning' }
  return null
})

const inboxFolderNames = computed(() => settingsState.uploads.map((u) => u.name || u.path || 'Scanner').join(', '))

onMounted(() => {
  window.addEventListener('keydown', onKey)
  if (noFolders.value) {
    loading.value = false
    return
  }
  load()
})
onUnmounted(() => {
  clearTimeout(timer)
  window.removeEventListener('keydown', onKey)
})
</script>

<template>
  <div v-if="noFolders" class="setup-wrap">
    <SetupChecklist />
  </div>

  <div v-else class="inbox" :class="{ 'detail-open': mobileDetail }">
    <!-- The list -->
    <aside class="list-pane" aria-label="Documents">
      <div class="list-head">
        <div class="seg" role="tablist">
          <button type="button" role="tab" :aria-selected="view === 'review'" :class="{ active: view === 'review' }" @click="view = 'review'">
            To review <span class="count-badge">{{ pending.length }}</span>
          </button>
          <button type="button" role="tab" :aria-selected="view === 'rejected'" :class="{ active: view === 'rejected' }" @click="view = 'rejected'">
            Not filed <span class="count-badge">{{ rejected.length }}</span>
          </button>
        </div>
        <button
          v-if="view === 'review' && pending.length + errored.length > 0"
          type="button"
          class="btn btn-ghost btn-sm btn-icon"
          :disabled="reprocessingAll"
          title="Suggest again for every document waiting here"
          aria-label="Suggest again for all"
          @click="reprocessAll"
        ><Icon name="refresh" /></button>
        <button
          v-if="view === 'rejected' && rejected.length > 0"
          type="button"
          class="btn btn-ghost btn-sm btn-icon btn-danger-ghost"
          :disabled="deletingAll"
          title="Delete every document under “Not filed”"
          aria-label="Delete all not filed"
          @click="deleteAllRejected"
        ><Icon name="trash" /></button>
      </div>

      <div class="banners">
        <div v-if="enginesProblem" class="alert alert-danger">
          <Icon name="alert" />
          <div class="alert-body">
            <strong>New documents can't be read right now.</strong>
            <p>{{ enginesProblem }}. They wait here until it's back.</p>
          </div>
        </div>
        <div v-if="settingsState.problem" class="alert alert-warning">
          <Icon name="alert" />
          <div class="alert-body">
            {{ settingsState.problem }}
            <p><RouterLink to="/settings">Check your folders</RouterLink></p>
          </div>
        </div>
        <div v-if="indexNote?.tone === 'info'" class="alert alert-info">
          <Icon name="info" />
          <div class="alert-body">
            {{ settingsState.archives.length > 1 ? 'Your archives are' : 'Your archive is' }} being indexed ({{ indexNote.pct }}%). Suggestions get better as the index fills in.
          </div>
        </div>
        <div v-else-if="indexNote?.tone === 'warning'" class="alert alert-warning">
          <Icon name="info" />
          <div class="alert-body">
            {{ settingsState.archives.length > 1 ? "Your archives aren't" : "Your archive isn't" }} indexed yet, so suggestions have nothing to compare with.
            <p><RouterLink to="/archive">Go to Archives</RouterLink></p>
          </div>
        </div>
        <p v-if="loadError" class="alert alert-danger"><Icon name="alert" /><span class="alert-body">{{ loadError }}</span></p>
      </div>

      <div v-if="loading" class="list-skeleton">
        <div v-for="n in 4" :key="n" class="skeleton" />
      </div>

      <div v-else-if="!ordered.length" class="list-empty">
        <template v-if="view === 'review'">
          <Icon name="check-circle" :size="28" />
          <strong>All caught up</strong>
          <span>New documents in {{ inboxFolderNames }} appear here.</span>
        </template>
        <template v-else>
          <strong>Nothing set aside</strong>
          <span>Documents you choose not to file are kept here.</span>
        </template>
      </div>

      <div v-else ref="listEl" class="list" role="listbox" aria-label="Documents" tabindex="-1">
        <template v-for="g in groups" :key="g.key">
          <h3 v-if="g.label" class="group">{{ g.label }} <span>{{ g.items.length }}</span></h3>
          <button
            v-for="it in g.items"
            :key="it.id"
            type="button"
            role="option"
            class="row"
            :class="[{ selected: it.id === selectedId }, 'row-' + it.kind]"
            :aria-selected="it.id === selectedId"
            @click="select(it.id)"
          >
            <span class="thumb">
              <img v-if="it.kind !== 'processing'" :src="thumbnailUrl(it.id)" alt="" loading="lazy" @error="$event.target.style.display = 'none'" />
              <Icon name="file" :size="18" />
            </span>
            <span class="row-main">
              <span class="row-title" :class="{ mono: it.kind !== 'pending' || !it.suggestedFilename }">
                {{ it.kind === 'pending' && it.suggestedFilename ? it.suggestedFilename : fileName(it.sourcePath) }}
              </span>
              <span v-if="it.kind === 'pending'" class="row-sub">
                <Icon name="folder" :size="12" /> <ArchivePath :path="it.suggestedDir ?? ''" />
              </span>
              <span v-else-if="it.kind === 'processing'" class="row-sub">
                <span class="spinner" /> {{ stageLabels[it.stage] ?? 'Waiting to be read' }}
              </span>
              <span v-else-if="it.kind === 'error'" class="row-sub err">
                <Icon name="alert" :size="12" /> {{ stageLabels[it.errorStage] ? `Failed while ${stageLabels[it.errorStage].toLowerCase()}` : 'Failed' }}
              </span>
              <span v-else class="row-sub">{{ it.docType || 'Not filed' }}</span>
              <span v-if="it.kind === 'processing'" class="progress row-progress" :class="{ indeterminate: !it.stageProgress }">
                <div :style="{ width: Math.round((it.stageProgress ?? 0) * 100) + '%' }" />
              </span>
            </span>
            <span class="row-meta">
              <span class="faint">{{ ago(it.createdAt) }}</span>
              <span v-if="it.kind === 'pending' && it.confidence < 0.5" class="check-tag" title="Low confidence — have a closer look">Check</span>
            </span>
          </button>
        </template>
      </div>

      <footer class="list-foot faint">
        <span><span class="kbd">↑</span> <span class="kbd">↓</span> move</span>
        <span><span class="kbd">{{ isMac ? '⌘' : 'Ctrl' }}</span> <span class="kbd">↵</span> accept</span>
        <RouterLink :to="{ name: 'archive', query: { tab: 'recent' } }" class="foot-link">Recently filed</RouterLink>
      </footer>
    </aside>

    <!-- The document -->
    <section class="doc-pane" aria-label="Document preview">
      <iframe v-if="selected" :key="selected.id" class="doc-frame" :src="pendingFileUrl(selected.id)" title="Document preview" />
      <div v-else class="doc-empty faint">
        <Icon name="file" :size="40" />
        <span>Select a document to see it here.</span>
      </div>
    </section>

    <!-- Where it goes -->
    <section class="panel-pane" aria-label="Where it goes">
      <div class="panel-top">
        <button type="button" class="btn btn-ghost btn-sm back" @click="mobileDetail = false">
          <Icon name="chevron-left" /> Inbox
        </button>
        <button v-if="selected" type="button" class="btn btn-sm show-doc" @click="docModal = true">
          <Icon name="eye" /> View document
        </button>
      </div>

      <div v-if="!selected" class="panel-empty faint">
        <template v-if="!loading">Nothing selected.</template>
      </div>

      <DecisionPanel
        v-else-if="selected.kind === 'pending'"
        ref="panel"
        :key="selected.id"
        :item="selected"
        @accepted="onAccepted"
        @rejected="onRejected"
        @reprocess="load"
        @delete="remove"
      />

      <div v-else-if="selected.kind === 'processing'" class="state-view">
        <span class="spinner big" />
        <h2>Reading this document…</h2>
        <p class="mono faint">{{ selected.sourcePath }}</p>
        <p>{{ stageLabels[selected.stage] ?? 'Waiting for its turn' }}<template v-if="selected.stageDetail"> · {{ selected.stageDetail }}</template></p>
        <div class="progress" :class="{ indeterminate: !selected.stageProgress }">
          <div :style="{ width: Math.round((selected.stageProgress ?? 0) * 100) + '%' }" />
        </div>
        <p class="faint small">This usually takes under a minute. The suggestion appears here when it's ready.</p>
        <details v-if="selected.stageOutput" class="live">
          <summary>Show live output</summary>
          <pre :ref="(el) => { if (el) el.scrollTop = el.scrollHeight }">{{ selected.stageOutput }}</pre>
        </details>
      </div>

      <div v-else-if="selected.kind === 'error'" class="state-view">
        <Icon name="alert" :size="28" class="err-icon" />
        <h2>This document couldn't be read</h2>
        <p class="mono faint">{{ selected.sourcePath }}</p>
        <pre class="err-msg">{{ selected.error }}</pre>
        <p class="faint small">
          Often the language model or OCR service wasn't reachable. Once it's back, try again.
        </p>
        <div class="state-actions">
          <button type="button" class="btn btn-primary" :disabled="busyIds.has(selected.id)" @click="retry(selected)">
            <Icon name="refresh" /> Try again
          </button>
          <button type="button" class="btn" :disabled="busyIds.has(selected.id)" @click="dismiss(selected)">Don't file</button>
          <button type="button" class="btn btn-danger-ghost" :disabled="busyIds.has(selected.id)" @click="remove(selected)">
            <Icon name="trash" /> Delete
          </button>
        </div>
      </div>

      <div v-else class="state-view">
        <h2 class="cap">{{ selected.docType || 'Not filed' }}</h2>
        <p class="mono faint">{{ selected.sourcePath }}</p>
        <p v-if="selected.summary">{{ selected.summary }}</p>
        <p class="faint small">
          You chose not to file this document. It stays in your inbox folder and Docifier leaves it alone.
          <template v-if="selected.suggestedDir">It was suggested for <span class="mono">{{ selected.suggestedDir }}</span>.</template>
        </p>
        <div class="state-actions">
          <button type="button" class="btn btn-primary" :disabled="busyIds.has(selected.id)" @click="retry(selected)">
            <Icon name="undo" /> Review again
          </button>
          <button type="button" class="btn btn-danger-ghost" :disabled="busyIds.has(selected.id)" @click="remove(selected)">
            <Icon name="trash" /> Delete
          </button>
        </div>
      </div>
    </section>

    <Teleport to="body">
      <div v-if="docModal && selected" class="modal-overlay" @click.self="docModal = false">
        <div class="modal modal-wide" role="dialog" aria-modal="true" aria-label="Document" tabindex="-1" @keydown.esc="docModal = false">
          <div class="modal-header">
            <h2 class="mono">{{ fileName(selected.sourcePath) }}</h2>
            <div class="page-actions">
              <a class="btn btn-sm" :href="pendingFileUrl(selected.id)" target="_blank" rel="noopener"><Icon name="external" /> New tab</a>
              <button type="button" class="btn btn-sm" @click="docModal = false">Close</button>
            </div>
          </div>
          <iframe class="modal-frame" :src="pendingFileUrl(selected.id)" title="Document" />
        </div>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.setup-wrap {
  max-width: 760px;
  margin: 0 auto;
  padding: 2rem 1.5rem;
}

.inbox {
  display: grid;
  grid-template-columns: 340px minmax(0, 1fr) 440px;
  height: 100%;
}

/* --- list --- */

.list-pane {
  display: flex;
  flex-direction: column;
  min-height: 0;
  border-right: 1px solid var(--border);
  background: var(--surface);
}

.list-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.5rem;
  padding: 0.75rem 0.8rem 0.6rem;
}

.banners {
  padding: 0 0.8rem;
}

.banners .alert {
  font-size: 0.8rem;
  margin-bottom: 0.6rem;
}

.list-skeleton {
  padding: 0.5rem 0.8rem;
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
}

.list-skeleton .skeleton {
  height: 64px;
}

.list-empty {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 0.35rem;
  padding: 2rem 1.5rem;
  text-align: center;
  color: var(--text-muted);
  font-size: 0.85rem;
}

.list-empty .icon {
  color: var(--success);
  margin-bottom: 0.3rem;
}

.list-empty strong {
  color: var(--text);
  font-size: 1rem;
}

.list {
  flex: 1;
  overflow-y: auto;
  padding: 0 0.4rem 0.6rem;
  outline: none;
}

.group {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin: 0.7rem 0.5rem 0.3rem;
  font-size: 0.72rem;
  font-weight: 650;
  text-transform: uppercase;
  letter-spacing: 0.05em;
  color: var(--text-faint);
}

.row {
  display: flex;
  align-items: flex-start;
  gap: 0.65rem;
  width: 100%;
  padding: 0.55rem 0.55rem;
  border: 0;
  border-radius: var(--radius);
  background: none;
  color: var(--text);
  text-align: left;
  cursor: pointer;
}

.row:hover {
  background: var(--surface-muted);
}

.row.selected {
  background: var(--accent-soft);
  box-shadow: inset 3px 0 0 var(--accent);
}

.thumb {
  position: relative;
  flex: none;
  width: 38px;
  height: 50px;
  border-radius: 4px;
  border: 1px solid var(--border);
  background: var(--surface-muted);
  overflow: hidden;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-faint);
}

.thumb img {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: cover;
  object-position: top;
  background: #fff;
}

.row-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 0.15rem;
}

.row-title {
  font-size: 0.86rem;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.row-title.mono {
  font-weight: 500;
}

.row-sub {
  display: flex;
  align-items: center;
  gap: 0.3rem;
  font-size: 0.78rem;
  color: var(--text-muted);
  overflow: hidden;
  white-space: nowrap;
}

.row-sub :deep(.archive-path) {
  flex-wrap: nowrap;
  overflow: hidden;
}

.row-sub :deep(.rest) {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.row-sub.err {
  color: var(--danger);
}

.row-sub .spinner {
  width: 11px;
  height: 11px;
  border-width: 1.5px;
}

.row-progress {
  height: 3px;
  margin-top: 0.3rem;
}

.row-meta {
  flex: none;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 0.3rem;
  font-size: 0.72rem;
}

.check-tag {
  padding: 0.02rem 0.4rem;
  border-radius: 999px;
  background: var(--warning-soft);
  color: var(--warning);
  font-weight: 650;
}

.list-foot {
  display: flex;
  align-items: center;
  gap: 0.9rem;
  padding: 0.55rem 0.9rem;
  border-top: 1px solid var(--border);
  font-size: 0.72rem;
}

.foot-link {
  margin-left: auto;
  font-size: 0.78rem;
}

/* --- document --- */

.doc-pane {
  min-width: 0;
  min-height: 0;
  background: var(--surface-sunken);
  display: flex;
}

.doc-frame {
  flex: 1;
  border: 0;
  width: 100%;
  height: 100%;
}

.doc-empty {
  margin: auto;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 0.6rem;
  font-size: 0.9rem;
}

/* --- decision --- */

.panel-pane {
  min-height: 0;
  overflow-y: auto;
  padding: 1.1rem 1.3rem 2rem;
  border-left: 1px solid var(--border);
  background: var(--surface);
}

.panel-top {
  display: none;
  justify-content: space-between;
  margin-bottom: 0.8rem;
}

.panel-empty {
  padding: 3rem 0;
  text-align: center;
}

.state-view {
  display: flex;
  flex-direction: column;
  gap: 0.7rem;
}

.state-view h2 {
  font-size: 1.1rem;
}

.state-view p {
  margin: 0;
  overflow-wrap: anywhere;
}

.cap {
  text-transform: capitalize;
}

.small {
  font-size: 0.8rem;
}

.spinner.big {
  width: 24px;
  height: 24px;
  border-width: 3px;
}

.err-icon {
  color: var(--danger);
}

.err-msg {
  margin: 0;
  padding: 0.6rem 0.75rem;
  border-radius: var(--radius-sm);
  background: var(--danger-soft);
  border: 1px solid var(--danger-border);
  font-family: var(--font-mono);
  font-size: 0.78rem;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.state-actions {
  display: flex;
  gap: 0.5rem;
  margin-top: 0.3rem;
}

.live summary {
  cursor: pointer;
  font-size: 0.8rem;
  color: var(--text-muted);
}

.live pre {
  margin: 0.5rem 0 0;
  max-height: 260px;
  overflow-y: auto;
  padding: 0.6rem 0.7rem;
  border-radius: var(--radius-sm);
  background: var(--surface-muted);
  font-family: var(--font-mono);
  font-size: 0.75rem;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  color: var(--text-muted);
}

/* Not wide enough for the document column: it opens on demand. */
@media (max-width: 1280px) {
  .inbox {
    grid-template-columns: 320px minmax(0, 1fr);
  }
  .doc-pane {
    display: none;
  }
  .panel-pane {
    border-left: 0;
  }
  .panel-top {
    display: flex;
    justify-content: flex-end;
  }
  .panel-top .back {
    display: none;
  }
  .panel-pane > :not(.panel-top) {
    max-width: 640px;
  }
}

/* A phone: the list, or the selected document. */
@media (max-width: 760px) {
  .inbox {
    grid-template-columns: 1fr;
  }
  .panel-pane {
    display: none;
    padding: 0.8rem 1rem 2rem;
  }
  .inbox.detail-open .list-pane {
    display: none;
  }
  .inbox.detail-open .panel-pane {
    display: block;
  }
  .panel-top {
    justify-content: space-between;
  }
  .panel-top .back {
    display: inline-flex;
  }
  .list-foot .kbd,
  .list-foot > span {
    display: none;
  }
}
</style>
