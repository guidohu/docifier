<script setup>
// The header's status pill: one glance tells whether docifier can work
// right now (engines up), and what it is busy with (reading new documents,
// indexing the archive). Click for the details.
import { computed, onUnmounted, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import Icon from './Icon.vue'
import { statusState } from '../statusStore.js'

const open = ref(false)
const root = ref(null)

const idx = computed(() => statusState.index)
const indexPercent = computed(() => {
  const s = idx.value
  if (!s?.running || !s.total) return null
  return Math.round((s.done / s.total) * 100)
})

const engines = computed(() => statusState.engines)
const enginesDown = computed(() => {
  const { ollama, ocr } = engines.value
  return (ollama && !ollama.ok) || (ocr && !ocr.ok)
})

// The pill: the most important thing first.
const pill = computed(() => {
  if (!statusState.loaded) return { tone: '', label: 'Checking…', icon: 'spinner', spin: true }
  if (enginesDown.value) return { tone: 'pill-err', label: 'Needs attention', icon: 'alert' }
  if (statusState.inbox.processing > 0) {
    const n = statusState.inbox.processing
    return { tone: 'pill-info', label: `Reading ${n} document${n === 1 ? '' : 's'}`, icon: 'spinner', spin: true }
  }
  if (idx.value?.running) {
    if (idx.value.paused) return { tone: 'pill-warn', label: 'Indexing paused', icon: 'pause' }
    return { tone: 'pill-info', label: `Indexing ${indexPercent.value ?? 0}%`, icon: 'spinner', spin: true }
  }
  if (idx.value?.scanning) return { tone: 'pill-info', label: 'Checking archive', icon: 'spinner', spin: true }
  return { tone: 'pill-ok', label: 'Ready', icon: 'dot' }
})

function engineLine(e, okText) {
  if (!e) return { tone: '', text: 'Checking…' }
  if (e.ok) return { tone: 'ok', text: okText }
  return { tone: 'err', text: e.error || 'Not reachable' }
}

const indexLine = computed(() => {
  const s = idx.value
  if (!s) return 'No archive set up yet'
  if (s.running) {
    const what = s.full ? 'Rebuilding index' : 'Indexing'
    return `${s.paused ? 'Paused' : what} — ${s.done.toLocaleString()} of ${s.total.toLocaleString()}`
  }
  if (s.stopped) return 'Stopped — not indexing on its own'
  if (s.scanned) {
    if (s.notIndexed > 0) return `${s.indexed.toLocaleString()} indexed, ${s.notIndexed.toLocaleString()} not yet`
    return `All ${s.indexed.toLocaleString()} documents indexed`
  }
  return `${(s.catalogCount ?? 0).toLocaleString()} documents indexed`
})

function onDocClick(e) {
  if (root.value && !root.value.contains(e.target)) open.value = false
}
watch(open, (o) => {
  if (o) document.addEventListener('mousedown', onDocClick)
  else document.removeEventListener('mousedown', onDocClick)
})
onUnmounted(() => document.removeEventListener('mousedown', onDocClick))
</script>

<template>
  <div ref="root" class="status" @keydown.esc="open = false">
    <button
      type="button"
      class="pill status-pill"
      :class="pill.tone"
      :aria-expanded="open"
      aria-haspopup="dialog"
      @click="open = !open"
    >
      <Icon :name="pill.icon" :size="pill.icon === 'dot' ? 10 : 13" :spin="pill.spin" />
      {{ pill.label }}
    </button>

    <div v-if="open" class="popover card" role="dialog" aria-label="System status">
      <h3>Status</h3>
      <ul>
        <li>
          <span class="k">Language model</span>
          <span class="v" :class="engineLine(engines.ollama, 'Ready').tone">{{ engineLine(engines.ollama, 'Ready').text }}</span>
        </li>
        <li>
          <span class="k">Text recognition (OCR)</span>
          <span class="v" :class="engineLine(engines.ocr, 'Ready').tone">{{ engineLine(engines.ocr, 'Ready').text }}</span>
        </li>
        <li>
          <span class="k">Archive index</span>
          <span class="v">
            {{ indexLine }}
          </span>
        </li>
        <li v-if="idx?.running" class="bar">
          <div class="progress" :class="{ paused: idx.paused }"><div :style="{ width: (indexPercent ?? 0) + '%' }" /></div>
        </li>
        <li>
          <span class="k">Inbox</span>
          <span class="v">
            {{ statusState.inbox.pending }} to review<template v-if="statusState.inbox.processing">, {{ statusState.inbox.processing }} being read</template><template v-if="statusState.inbox.errored">, {{ statusState.inbox.errored }} failed</template>
          </span>
        </li>
      </ul>
      <p v-if="enginesDown" class="hint">
        New documents wait until the engines are back; nothing is lost. Your administrator can check
        <code>docker compose ps</code> and <code>docker compose logs</code>.
      </p>
      <div class="links">
        <RouterLink :to="{ name: 'archive' }" @click="open = false">Archives &amp; index</RouterLink>
        <RouterLink :to="{ name: 'settings', params: { section: 'system' } }" @click="open = false">System details</RouterLink>
      </div>
    </div>
  </div>
</template>

<style scoped>
.status {
  position: relative;
}

.status-pill {
  border: 1px solid transparent;
  cursor: pointer;
  padding: 0.28rem 0.7rem;
  font-size: 0.78rem;
}

.status-pill:hover {
  border-color: currentColor;
}

.popover {
  position: absolute;
  right: 0;
  top: calc(100% + 8px);
  width: 330px;
  padding: 0.9rem 1rem;
  box-shadow: var(--shadow-lg);
  z-index: 50;
}

.popover h3 {
  font-size: 0.8rem;
  text-transform: uppercase;
  letter-spacing: 0.04em;
  color: var(--text-faint);
  margin-bottom: 0.6rem;
}

ul {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  font-size: 0.85rem;
}

li {
  display: flex;
  justify-content: space-between;
  gap: 1rem;
}

li.bar {
  display: block;
  margin-top: -0.2rem;
}

.k {
  color: var(--text-muted);
  flex: none;
}

.v {
  text-align: right;
}

.v.ok {
  color: var(--success);
}

.v.err {
  color: var(--danger);
}

.hint {
  margin: 0.8rem 0 0;
  font-size: 0.8rem;
  color: var(--text-muted);
}

.links {
  display: flex;
  justify-content: space-between;
  margin-top: 0.9rem;
  padding-top: 0.7rem;
  border-top: 1px solid var(--border);
  font-size: 0.82rem;
}

@media (max-width: 640px) {
  .popover {
    position: fixed;
    left: 1rem;
    right: 1rem;
    top: calc(var(--header-h) + 4px);
    width: auto;
  }
}
</style>
