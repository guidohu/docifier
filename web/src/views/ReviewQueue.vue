<script setup>
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import PendingCard from '../components/PendingCard.vue'
import NoFolders from '../components/NoFolders.vue'
import ArchivePath from '../components/ArchivePath.vue'
import { settingsState } from '../settingsStore.js'
import { formatDateTime } from '../time.js'
import { fetchAccepted, fetchPending, pendingFileUrl, reprocessAllPending, rejectPending, retryPending, undoAccepted } from '../api.js'

const processing = ref([])
const pending = ref([])
const errored = ref([])
const rejected = ref([])

// Documents docifier has moved into the archive, newest first, which can be
// moved back. Only a page is loaded; "Show more" asks for more.
const accepted = ref({ items: [], total: 0 })
const acceptedLimit = ref(10)
const undoing = reactive({})
const undoError = ref('')
const loading = ref(true)
const loadError = ref('')
let timer = null

// Which pending item's PDF is shown in the right-hand pane. Clicking or
// focusing a card selects it; if nothing (or a no-longer-listed item) is
// selected, fall back to the first card so the pane is never blank while
// there is something to review.
const selectedId = ref(null)
// Lets the user dismiss the viewer to give the cards the full width; the
// header's "Show PDF" button brings it back. Not reset on selection, since
// clicking into a card's fields counts as selecting it.
const previewOpen = ref(true)
const activeId = computed(() => {
  if (pending.value.some((p) => p.id === selectedId.value)) return selectedId.value
  return pending.value[0]?.id ?? null
})
const showPreview = computed(() => previewOpen.value && activeId.value !== null)
const activeItem = computed(() => pending.value.find((p) => p.id === activeId.value))

// Tracks items currently being retried, keyed by id -> the createdAt they
// had when retry was clicked. A poll result with a different createdAt (or
// the item no longer being in `errored` at all) means the retry resolved,
// so the "Retrying…" state clears itself without needing a websocket.
const retrying = reactive({})

const stageLabels = {
  extract: 'Reading document',
  analyze: 'Analyzing document',
  embed: 'Indexing',
  catalog: 'Loading archive',
  analyze: 'Reading date and summary',
  suggest: 'Suggesting destination',
}

async function load() {
  try {
    const data = await fetchPending()
    processing.value = data.processing ?? []
    pending.value = data.pending ?? []
    const nextErrored = data.errored ?? []
    // Newest first: the one you just rejected is the one you'd want back.
    rejected.value = [...(data.rejected ?? [])].reverse()

    for (const id of Object.keys(retrying)) {
      const match = nextErrored.find((e) => String(e.id) === id)
      if (!match || match.createdAt !== retrying[id]) {
        delete retrying[id]
      }
    }

    errored.value = nextErrored
    loadError.value = ''
    await loadAccepted()
  } catch (e) {
    loadError.value = e.message || 'Failed to load the review queue.'
  } finally {
    loading.value = false
    reschedule()
  }
}

// A failure here shouldn't hide the queue itself, so it is only noted.
async function loadAccepted() {
  try {
    accepted.value = await fetchAccepted(acceptedLimit.value)
  } catch (e) {
    // The next poll tries again.
  }
}

async function showMoreAccepted() {
  acceptedLimit.value += 20
  await loadAccepted()
}

async function undo(item) {
  undoing[item.id] = true
  undoError.value = ''
  try {
    await undoAccepted(item.id)
    // It is back in the upload folder and in the queue: refresh both lists now.
    await load()
  } catch (e) {
    undoError.value = `${item.originalName}: ${e.message || 'Could not undo.'}`
  } finally {
    delete undoing[item.id]
  }
}

// Polls faster while something is actively processing — tokens stream in
// on the backend every second or so, and a document rarely takes more than
// a couple of minutes, so a tighter loop here feels live without being
// wasteful. Falls back to a slow idle poll once nothing is in flight.
function reschedule() {
  clearTimeout(timer)
  const interval = processing.value.length > 0 ? 2000 : 8000
  timer = setTimeout(load, interval)
}

async function onResolved(id) {
  pending.value = pending.value.filter((p) => p.id !== id)
  // An accepted item is gone for good, but a rejected one now belongs in
  // the Rejected list, which only the server knows about.
  await load()
}

const reprocessingAll = ref(false)
const canReprocessAll = computed(() => pending.value.length + errored.value.length > 0)

// Re-runs every ready and failed item, one after another (rejected ones are
// left alone). Edits made in the cards' fields are discarded, so ask first.
async function reprocessAll() {
  const count = pending.value.length + errored.value.length
  if (!window.confirm(`Reprocess ${count} document${count === 1 ? '' : 's'}? Suggestions will be regenerated and any edits you made are lost.`)) return
  reprocessingAll.value = true
  try {
    const res = await reprocessAllPending()
    loadError.value = res?.skipped
      ? `${res.skipped} document${res.skipped === 1 ? ' was' : 's were'} skipped because the file no longer exists.`
      : ''
    await load()
  } catch (e) {
    loadError.value = e.message || 'Failed to reprocess.'
  } finally {
    reprocessingAll.value = false
  }
}

function fileName(path) {
  return path.split(/[\\/]/).pop()
}

async function dismiss(id) {
  try {
    await rejectPending(id)
    errored.value = errored.value.filter((e) => e.id !== id)
    await load()
  } catch (e) {
    loadError.value = e.message || 'Failed to dismiss.'
  }
}

async function retry(item) {
  retrying[item.id] = item.createdAt
  try {
    await retryPending(item.id)
    // The server already flipped it to "processing"; refresh now rather
    // than waiting for the next poll so it visibly leaves its old list.
    await load()
  } catch (e) {
    delete retrying[item.id]
    loadError.value = e.message || 'Failed to retry.'
  }
}

// Scans are only processed once there is at least one upload folder and one
// archive folder; until then there is nothing to show but how to set that up.
const noFolders = computed(() => settingsState.uploads.length === 0 || settingsState.archives.length === 0)

onMounted(() => {
  if (noFolders.value) {
    loading.value = false
    return
  }
  // New scans can land at any time, so poll instead of requiring a manual
  // refresh; load() reschedules itself each time at a rate that depends on
  // whether anything is currently processing (see reschedule()).
  load()
})
onUnmounted(() => clearTimeout(timer))
</script>

<template>
  <div class="review" :class="{ 'has-pdf': showPreview && !noFolders }">
  <div class="review-main">
    <div class="page-head">
      <h1>Review queue</h1>
      <div class="head-actions">
        <button
          v-if="canReprocessAll"
          type="button"
          class="btn btn-sm"
          :disabled="reprocessingAll"
          title="Run every ready and failed document through the pipeline again"
          @click="reprocessAll"
        >{{ reprocessingAll ? 'Reprocessing…' : 'Reprocess all' }}</button>
        <button
          v-if="!previewOpen && activeId !== null"
          type="button"
          class="btn btn-sm"
          @click="previewOpen = true"
        >Show PDF</button>
      </div>
    </div>
    <p class="subtitle">
      Each scan waits here until you approve its destination. Nothing moves until you click Accept.
    </p>

    <NoFolders v-if="noFolders" :detail="settingsState.warning" />

    <template v-else>
    <p v-if="settingsState.problem" class="load-error">
      A folder can't be used right now: {{ settingsState.problem }}
      <RouterLink to="/settings">Check Settings</RouterLink>
    </p>

    <p v-if="loadError" class="load-error">{{ loadError }}</p>

    <div v-if="loading" class="skeleton-list">
      <div class="card skeleton" v-for="n in 2" :key="n" />
    </div>

    <template v-else>
      <div v-if="processing.length === 0 && pending.length === 0 && errored.length === 0" class="empty card">
        <p>Nothing waiting for review.</p>
        <p class="hint">Drop a PDF into one of your input folders and it'll show up here.</p>
      </div>

      <template v-if="processing.length">
        <h2>Processing</h2>
        <div class="card processing-item" v-for="item in processing" :key="item.id">
          <div class="processing-row">
            <span class="spinner" aria-hidden="true" />
            <span class="meta mono">{{ item.sourcePath }}</span>
            <span class="processing-label">{{ stageLabels[item.stage] ?? 'Starting…' }}</span>
            <span v-if="item.createdAt" class="meta timestamp">started {{ item.createdAt }}</span>
          </div>

          <!-- stageProgress is an approximation (tokens generated vs. the
          model's token budget), not a literal "% of the document read" —
          the model reads all pages in one call, so there's no true
          per-page signal to show. Steps that aren't a model call (embed,
          catalog) have no progress fraction, so the bar runs indeterminate
          instead of sitting frozen at 0%. -->
          <div class="progress-track" :class="{ indeterminate: !item.stageProgress }">
            <div class="progress-fill" :style="{ width: Math.round((item.stageProgress ?? 0) * 100) + '%' }" />
          </div>
          <span v-if="item.stageDetail" class="meta progress-detail">{{ item.stageDetail }}</span>

          <details v-if="item.stageOutput" class="output-details">
            <summary>Details</summary>
            <pre class="stage-output" :ref="(el) => { if (el) el.scrollTop = el.scrollHeight }">{{ item.stageOutput }}</pre>
          </details>
        </div>
      </template>

      <h2 v-if="pending.length && (processing.length || errored.length)">Ready for review</h2>
      <TransitionGroup name="fade" tag="div">
        <PendingCard
          v-for="item in pending"
          :key="item.id"
          :item="item"
          :selected="item.id === activeId"
          @select="selectedId = $event"
          @resolved="onResolved(item.id)"
          @reprocess="load"
        />
      </TransitionGroup>

      <template v-if="errored.length">
        <h2>Failed to process</h2>
        <div class="card error-item" v-for="item in errored" :key="item.id">
          <div class="error-head">
            <span v-if="item.errorStage" class="badge badge-low">{{ stageLabels[item.errorStage] ?? item.errorStage }}</span>
            <span class="meta mono">{{ item.sourcePath }}</span>
            <span v-if="item.createdAt" class="meta timestamp">{{ item.createdAt }}</span>
          </div>
          <pre class="err-msg">{{ item.error }}</pre>
          <div class="actions">
            <button
              class="btn btn-sm btn-primary"
              :disabled="!!retrying[item.id]"
              @click="retry(item)"
            >{{ retrying[item.id] ? 'Retrying…' : 'Retry' }}</button>
            <button class="btn btn-sm" :disabled="!!retrying[item.id]" @click="dismiss(item.id)">Dismiss</button>
          </div>
        </div>
      </template>

      <template v-if="accepted.items.length">
        <h2>Accepted</h2>
        <p class="rejected-hint">
          Documents docifier has moved into your archive. <strong>Undo</strong> moves one back to your
          input folder under the name it arrived with, and puts it back in the queue.
        </p>
        <p v-if="undoError" class="load-error">{{ undoError }}</p>
        <div class="card accepted-item" v-for="item in accepted.items" :key="item.id">
          <div class="accepted-row">
            <div class="accepted-info">
              <div class="accepted-names">
                <span class="mono accepted-from" :title="'Name it had in the input folder'">{{ item.originalName }}</span>
                <span class="accepted-arrow" aria-hidden="true">→</span>
                <ArchivePath class="mono accepted-to" :title="'Where it is now'" :path="item.destination" />
              </div>
              <span class="meta">
                <template v-if="item.docType">{{ item.docType }} · </template>{{ formatDateTime(item.acceptedAt) }}
              </span>
            </div>
            <button
              class="btn btn-sm"
              :disabled="!!undoing[item.id]"
              :title="`Move it back to the input folder as ${item.originalName}`"
              @click="undo(item)"
            >{{ undoing[item.id] ? 'Undoing…' : 'Undo' }}</button>
          </div>
        </div>
        <button v-if="accepted.total > accepted.items.length" type="button" class="btn btn-sm" @click="showMoreAccepted">
          Show more ({{ accepted.total - accepted.items.length }} older)
        </button>
      </template>

      <template v-if="rejected.length">
        <h2>Rejected</h2>
        <p class="rejected-hint">Kept in your input folder and left alone until you reprocess them.</p>
        <div class="card rejected-item" v-for="item in rejected" :key="item.id">
          <div class="rejected-row">
            <div class="rejected-info">
              <span class="mono rejected-name">{{ fileName(item.sourcePath) }}</span>
              <span v-if="item.docType" class="meta">{{ item.docType }}</span>
            </div>
            <a class="btn btn-sm" :href="pendingFileUrl(item.id)" target="_blank" rel="noopener">Open PDF</a>
            <button
              class="btn btn-sm btn-primary"
              :disabled="!!retrying[item.id]"
              @click="retry(item)"
            >{{ retrying[item.id] ? 'Reprocessing…' : 'Reprocess' }}</button>
          </div>
          <span v-if="item.summary" class="meta rejected-summary">{{ item.summary }}</span>
        </div>
      </template>
    </template>
    </template>
  </div>

  <aside v-if="showPreview && !noFolders" class="review-pdf card">
    <div class="pdf-header">
      <strong class="mono">{{ activeItem ? fileName(activeItem.sourcePath) : '' }}</strong>
      <div class="pdf-actions">
        <a class="btn btn-sm" :href="pendingFileUrl(activeId)" target="_blank" rel="noopener">Open in new tab</a>
        <button type="button" class="btn btn-sm" aria-label="Close preview" @click="previewOpen = false">Close</button>
      </div>
    </div>
    <iframe :key="activeId" class="pdf-frame" :src="pendingFileUrl(activeId)" title="Document preview" />
  </aside>
  </div>
</template>

<style scoped>
.review.has-pdf {
  display: grid;
  grid-template-columns: minmax(0, 5fr) minmax(0, 6fr);
  gap: 1.5rem;
  align-items: start;
}

.review:not(.has-pdf) .review-main {
  max-width: 880px;
  margin: 0 auto;
}

.review-pdf {
  position: sticky;
  top: 5rem;
  height: calc(100vh - 7rem);
  display: flex;
  flex-direction: column;
  padding: 0.9rem;
}

.pdf-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.75rem;
  margin-bottom: 0.7rem;
}

.page-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
}

.head-actions {
  display: flex;
  gap: 0.4rem;
}

.pdf-actions {
  display: flex;
  gap: 0.4rem;
  flex: none;
}

.pdf-header strong {
  font-size: 0.85rem;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.pdf-frame {
  flex: 1;
  width: 100%;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface-muted);
}

/* Too narrow for two columns: drop the embedded viewer; each card keeps
   an "Open PDF" link instead. */
@media (max-width: 1000px) {
  .review.has-pdf {
    display: block;
  }
  .review-pdf {
    display: none;
  }
}

.subtitle {
  color: var(--text-muted);
  font-size: 0.92rem;
  margin: 0.4rem 0 1.6rem;
}

h2 {
  font-size: 1rem;
  margin: 2.2rem 0 0.9rem;
  color: var(--text-muted);
}

.load-error {
  color: var(--danger);
  background: var(--danger-soft);
  border: 1px solid var(--danger-border);
  border-radius: var(--radius-sm);
  padding: 0.6rem 0.9rem;
  font-size: 0.88rem;
}

.empty {
  padding: 2.5rem;
  text-align: center;
  color: var(--text-muted);
}

.empty p {
  margin: 0.2rem 0;
}

.empty .hint {
  font-size: 0.85rem;
  color: var(--text-faint);
}

.skeleton-list .skeleton {
  height: 168px;
  margin-bottom: 1rem;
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

.processing-item {
  padding: 0.9rem 1.1rem;
  margin-bottom: 1rem;
}

.processing-row {
  display: flex;
  align-items: center;
  gap: 0.6rem;
  flex-wrap: wrap;
}

.processing-item .meta {
  font-size: 0.82rem;
  color: var(--text-muted);
}

.processing-label {
  font-size: 0.85rem;
  color: var(--text);
}

.progress-detail {
  display: block;
  margin-top: 0.4rem;
  font-size: 0.78rem;
  color: var(--text-faint);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}

.processing-item .timestamp {
  margin-left: auto;
  color: var(--text-faint);
}

.progress-track {
  position: relative;
  height: 6px;
  margin-top: 0.7rem;
  border-radius: 3px;
  background: var(--surface-muted);
  overflow: hidden;
}

.progress-fill {
  height: 100%;
  border-radius: 3px;
  background: var(--accent);
  transition: width 0.4s ease;
}

.progress-track.indeterminate .progress-fill {
  position: absolute;
  top: 0;
  left: -40%;
  width: 40% !important;
  animation: indeterminate 1.4s ease-in-out infinite;
}

@keyframes indeterminate {
  0% {
    left: -40%;
  }
  100% {
    left: 100%;
  }
}

.output-details {
  margin-top: 0.6rem;
}

.output-details summary {
  cursor: pointer;
  font-size: 0.8rem;
  color: var(--text-muted);
}

.stage-output {
  margin: 0.5rem 0 0;
  max-height: 220px;
  overflow-y: auto;
  padding: 0.6rem 0.7rem;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  font-size: 0.78rem;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  white-space: pre-wrap;
  word-break: break-word;
  color: var(--text-muted);
}

.spinner {
  width: 14px;
  height: 14px;
  border-radius: 50%;
  border: 2px solid var(--border);
  border-top-color: var(--accent);
  animation: spin 0.8s linear infinite;
  flex: none;
}

@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}

.error-item {
  padding: 1rem 1.1rem;
  border-color: var(--danger-border);
  background: var(--danger-soft);
  margin-bottom: 0.8rem;
}

.error-head {
  display: flex;
  align-items: center;
  gap: 0.6rem;
  flex-wrap: wrap;
  margin-bottom: 0.5rem;
}

.error-head .meta {
  font-size: 0.8rem;
  color: var(--text-muted);
}

.error-head .timestamp {
  margin-left: auto;
  color: var(--text-faint);
}

.err-msg {
  font-size: 0.82rem;
  margin: 0 0 0.8rem;
  padding: 0.6rem 0.7rem;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  white-space: pre-wrap;
  word-break: break-word;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  color: var(--text);
}

.actions {
  display: flex;
  gap: 0.5rem;
}

.accepted-item {
  padding: 0.7rem 1rem;
  margin-bottom: 0.6rem;
}

.accepted-row {
  display: flex;
  align-items: center;
  gap: 0.8rem;
}

.accepted-info {
  flex: 1;
  min-width: 0;
}

.accepted-names {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 0.15rem 0.5rem;
  font-size: 0.82rem;
}

.accepted-from {
  color: var(--text-muted);
}

.accepted-arrow {
  color: var(--text-faint);
}

.accepted-to {
  overflow-wrap: anywhere;
}

.accepted-info .meta {
  display: block;
  margin-top: 0.15rem;
  font-size: 0.78rem;
  color: var(--text-faint);
}

.rejected-hint {
  margin: -0.4rem 0 0.8rem;
  font-size: 0.82rem;
  color: var(--text-faint);
}

.rejected-item {
  padding: 0.7rem 1rem;
  margin-bottom: 0.6rem;
}

.rejected-row {
  display: flex;
  align-items: center;
  gap: 0.5rem;
}

.rejected-info {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: baseline;
  gap: 0.6rem;
}

.rejected-name {
  font-size: 0.85rem;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.rejected-item .meta {
  font-size: 0.8rem;
  color: var(--text-muted);
}

.rejected-summary {
  display: block;
  margin-top: 0.35rem;
}
</style>
