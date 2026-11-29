<script setup>
// The document indexing is reading right now, step by step: which steps are
// done (and how long they took), which one is running, and which are still
// to come or not needed. Between two documents (e.g. while paused) it shows
// the one just finished.
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { formatDuration, stepColor, stepHint, stepLabel } from '../processingSteps.js'
import Icon from './Icon.vue'

const props = defineProps({
  // { path, steps: [{ name, ms }], running, runningMs, elapsedMs, pages, ocrPages, note, done }
  file: { type: Object, default: null },
  paused: { type: Boolean, default: false },
})

// The steps indexing goes through, in order (internal/index).
const order = ['fetch', 'render', 'ocr', 'embed', 'save']

// The server's times are as of the last poll; count on between polls so the
// running step's clock doesn't jump.
const receivedAt = ref(Date.now())
const now = ref(Date.now())
let ticker = null
watch(() => props.file, () => { receivedAt.value = Date.now(); now.value = receivedAt.value })
onMounted(() => { ticker = setInterval(() => { now.value = Date.now() }, 250) })
onUnmounted(() => clearInterval(ticker))
const sincePoll = computed(() => (props.file && !props.file.done ? Math.max(0, now.value - receivedAt.value) : 0))

const fileName = computed(() => {
  const p = props.file?.path ?? ''
  return p.slice(p.lastIndexOf('/') + 1)
})
const folder = computed(() => {
  const p = props.file?.path ?? ''
  const i = p.lastIndexOf('/')
  return i < 0 ? '' : p.slice(0, i)
})

const plural = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`

const rows = computed(() => {
  const f = props.file
  if (!f) return []
  const timed = new Map((f.steps ?? []).map((s) => [s.name, s.ms]))
  const names = [...order, ...[...timed.keys(), f.running].filter((n) => n && !order.includes(n))]
  // How far the document got: steps before that which never ran were not needed.
  let reached = -1
  names.forEach((n, i) => {
    if (timed.has(n) || n === f.running) reached = i
  })
  return names.map((name, i) => {
    const running = name === f.running
    let state = 'pending'
    if (running) state = 'running'
    else if (timed.has(name)) state = 'done'
    else if (f.done || i < reached) state = 'skipped'
    const ms = running ? (timed.get(name) ?? 0) + f.runningMs + sincePoll.value : timed.get(name)
    return { name, state, ms, detail: detailOf(name, state, f) }
  })
})

function detailOf(name, state, f) {
  if (name === 'render' && state === 'done' && f.pages) return plural(f.pages, 'page')
  if (name === 'ocr') {
    if (state === 'skipped' && f.pages && !f.ocrPages) return 'not needed — every page has a text layer'
    if (state === 'skipped') return 'skipped'
    if (f.ocrPages && state !== 'pending') return `${plural(f.ocrPages, 'page')} without a text layer`
  }
  if (state === 'skipped') return 'skipped'
  return ''
}

const elapsed = computed(() => (props.file ? props.file.elapsedMs + sincePoll.value : 0))
</script>

<template>
  <div class="indexing-details" aria-live="polite">
    <p v-if="!file" class="faint waiting">
      <span v-if="!paused" class="spinner" /> {{ paused ? 'Paused before the first document.' : 'Listing your archive…' }}
    </p>

    <template v-else>
      <div class="head">
        <span class="faint which">{{ file.done ? 'Last document' : 'Now reading' }}</span>
        <span class="faint time">{{ file.done ? 'took' : '' }} {{ formatDuration(elapsed) }}</span>
      </div>
      <p class="name mono" :title="file.path">{{ fileName }}</p>
      <p class="folder mono faint" :title="file.path">
        <Icon name="folder" :size="13" /> {{ folder || 'Top of the archive' }}
      </p>

      <ol class="steps">
        <li v-for="r in rows" :key="r.name" class="step" :class="'step-' + r.state" :title="stepHint(r.name)">
          <span class="mark" aria-hidden="true">
            <span v-if="r.state === 'running'" class="spinner" />
            <Icon v-else-if="r.state === 'done'" name="check" :size="14" />
            <span v-else class="dot" />
          </span>
          <span class="swatch" :style="{ background: stepColor(r.name) }" aria-hidden="true" />
          <span class="label">{{ stepLabel(r.name) }}</span>
          <span v-if="r.detail" class="detail faint">{{ r.detail }}</span>
          <span class="ms">
            <template v-if="r.state === 'running' || r.state === 'done'">{{ formatDuration(r.ms) }}</template>
            <template v-else-if="r.state === 'pending'"><span class="faint">waiting</span></template>
          </span>
          <span class="sr-only">— {{ r.state }}</span>
        </li>
      </ol>

      <p v-if="file.note" class="note"><Icon name="info" :size="14" /> <span>{{ file.note }}</span></p>
    </template>
  </div>
</template>

<style scoped>
.indexing-details {
  margin-top: 0.9rem;
  padding: 0.85rem 1rem 0.9rem;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface-muted);
  font-size: 0.84rem;
}

.waiting {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  margin: 0;
}

.head {
  display: flex;
  justify-content: space-between;
  gap: 1rem;
  font-size: 0.72rem;
  text-transform: uppercase;
  letter-spacing: 0.05em;
  font-weight: 650;
}

.time {
  text-transform: none;
  letter-spacing: 0;
  font-weight: 500;
  font-variant-numeric: tabular-nums;
}

.name {
  margin: 0.25rem 0 0;
  font-weight: 600;
  overflow-wrap: anywhere;
}

.folder {
  display: flex;
  align-items: center;
  gap: 0.3rem;
  margin: 0.1rem 0 0;
  font-size: 0.78rem;
  overflow-wrap: anywhere;
}

.steps {
  list-style: none;
  margin: 0.7rem 0 0;
  padding: 0;
  display: grid;
  gap: 0.15rem;
}

.step {
  display: grid;
  grid-template-columns: 1.1rem 0.5rem auto 1fr auto;
  align-items: center;
  gap: 0.55rem;
  padding: 0.25rem 0.4rem;
  border-radius: var(--radius-sm);
}

.step-running {
  background: var(--surface);
  font-weight: 600;
}

.step-pending .label,
.step-skipped .label {
  color: var(--text-faint);
}

.step-skipped .label {
  text-decoration: line-through;
  text-decoration-color: var(--border-strong);
}

.step-pending .swatch,
.step-skipped .swatch {
  opacity: 0.35;
}

.mark {
  display: inline-flex;
  justify-content: center;
  color: var(--success);
}

.dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--border-strong);
}

.swatch {
  width: 0.5rem;
  height: 0.5rem;
  border-radius: 2px;
}

.detail {
  min-width: 0;
  font-weight: 400;
  font-size: 0.78rem;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ms {
  grid-column: 5;
  font-variant-numeric: tabular-nums;
  font-size: 0.8rem;
  text-align: right;
  white-space: nowrap;
}

.note {
  display: flex;
  align-items: flex-start;
  gap: 0.4rem;
  margin: 0.6rem 0 0;
  color: var(--text-muted);
  font-size: 0.8rem;
  overflow-wrap: anywhere;
}

.note .icon {
  flex: none;
  margin-top: 0.1rem;
  color: var(--accent);
}
</style>
