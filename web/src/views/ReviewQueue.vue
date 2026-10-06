<script setup>
import { onMounted, onUnmounted, reactive, ref } from 'vue'
import PendingCard from '../components/PendingCard.vue'
import { fetchPending, rejectPending, retryPending } from '../api.js'

const processing = ref([])
const pending = ref([])
const errored = ref([])
const loading = ref(true)
const loadError = ref('')
let timer = null

// Tracks items currently being retried, keyed by id -> the createdAt they
// had when retry was clicked. A poll result with a different createdAt (or
// the item no longer being in `errored` at all) means the retry resolved,
// so the "Retrying…" state clears itself without needing a websocket.
const retrying = reactive({})

const stageLabels = {
  extract: 'Reading document',
  embed: 'Indexing',
  catalog: 'Loading archive',
  suggest: 'Suggesting destination',
}

async function load() {
  try {
    const data = await fetchPending()
    processing.value = data.processing ?? []
    pending.value = data.pending ?? []
    const nextErrored = data.errored ?? []

    for (const id of Object.keys(retrying)) {
      const match = nextErrored.find((e) => String(e.id) === id)
      if (!match || match.createdAt !== retrying[id]) {
        delete retrying[id]
      }
    }

    errored.value = nextErrored
    loadError.value = ''
  } catch (e) {
    loadError.value = e.message || 'Failed to load the review queue.'
  } finally {
    loading.value = false
    reschedule()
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

function onResolved(id) {
  pending.value = pending.value.filter((p) => p.id !== id)
}

async function dismiss(id) {
  try {
    await rejectPending(id)
    errored.value = errored.value.filter((e) => e.id !== id)
  } catch (e) {
    loadError.value = e.message || 'Failed to dismiss.'
  }
}

async function retry(item) {
  retrying[item.id] = item.createdAt
  try {
    await retryPending(item.id)
  } catch (e) {
    delete retrying[item.id]
    loadError.value = e.message || 'Failed to retry.'
  }
}

onMounted(() => {
  // New scans can land at any time, so poll instead of requiring a manual
  // refresh; load() reschedules itself each time at a rate that depends on
  // whether anything is currently processing (see reschedule()).
  load()
})
onUnmounted(() => clearTimeout(timer))
</script>

<template>
  <div>
    <h1>Review queue</h1>
    <p class="subtitle">
      Each scan waits here until you approve its destination. Nothing moves until you click Accept.
    </p>

    <p v-if="loadError" class="load-error">{{ loadError }}</p>

    <div v-if="loading" class="skeleton-list">
      <div class="card skeleton" v-for="n in 2" :key="n" />
    </div>

    <template v-else>
      <div v-if="processing.length === 0 && pending.length === 0 && errored.length === 0" class="empty card">
        <p>Nothing waiting for review.</p>
        <p class="hint">Drop a PDF into your upload folder and it'll show up here.</p>
      </div>

      <template v-if="processing.length">
        <h2>Processing</h2>
        <div class="card processing-item" v-for="item in processing" :key="item.id">
          <span class="spinner" aria-hidden="true" />
          <span class="meta mono">{{ item.sourcePath }}</span>
          <span class="processing-label">{{ stageLabels[item.stage] ?? 'Starting…' }}</span>
          <span v-if="item.stageDetail" class="meta progress-detail">{{ item.stageDetail }}</span>
          <span v-if="item.createdAt" class="meta timestamp">started {{ item.createdAt }}</span>
        </div>
      </template>

      <h2 v-if="pending.length && (processing.length || errored.length)">Ready for review</h2>
      <TransitionGroup name="fade" tag="div">
        <PendingCard
          v-for="item in pending"
          :key="item.id"
          :item="item"
          @resolved="onResolved(item.id)"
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
    </template>
  </div>
</template>

<style scoped>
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
  display: flex;
  align-items: center;
  gap: 0.6rem;
  padding: 0.9rem 1.1rem;
  margin-bottom: 1rem;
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
  font-size: 0.78rem;
  color: var(--text-faint);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}

.processing-item .timestamp {
  margin-left: auto;
  color: var(--text-faint);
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
</style>
