<script setup>
// The documents docifier filed most recently, newest first and searchable,
// so one that went into the wrong place can be found again: shown in its
// folder, opened, or sent back to the review queue to be filed again.
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { fetchAccepted, undoAccepted } from '../api.js'
import { day, formatDateTime, formatTime } from '../time.js'
import Icon from './Icon.vue'

// reveal: { path, preview } — show the file in the archive browser.
// changed: a document left the archive.
const emit = defineEmits(['reveal', 'changed'])

const pageSize = 15
const lowConfidence = 0.5

const q = ref('')
const items = ref([])
const total = ref(0)
const loading = ref(true)
const loadingMore = ref(false)
const error = ref('')
const confirming = ref(null) // id of the item asked to be sent back
const undoing = reactive({})
const sentBack = ref('') // name of the document just sent back
let searchTimer = null
let seq = 0

const groups = computed(() => {
  const out = []
  for (const it of items.value) {
    const d = day(it.acceptedAt)
    let g = out[out.length - 1]
    if (!g || g.key !== d.key) {
      g = { key: d.key, label: d.label, items: [] }
      out.push(g)
    }
    g.items.push(it)
  }
  return out
})

function fileName(p) {
  return p.slice(p.lastIndexOf('/') + 1)
}

function folderOf(p) {
  const i = p.lastIndexOf('/')
  return i < 0 ? '' : p.slice(0, i)
}

function isPdf(p) {
  return p.toLowerCase().endsWith('.pdf')
}

function isLow(it) {
  return it.confidence > 0 && it.confidence < lowConfidence
}

async function load({ more = false } = {}) {
  const mine = ++seq
  if (more) loadingMore.value = true
  else loading.value = true
  error.value = ''
  try {
    const res = await fetchAccepted(pageSize, { q: q.value, offset: more ? items.value.length : 0 })
    if (mine !== seq) return // a newer search has started
    items.value = more ? [...items.value, ...res.items] : res.items
    total.value = res.total
  } catch (e) {
    if (mine === seq) error.value = e.message || 'Failed to load recent activity.'
  } finally {
    if (mine === seq) {
      loading.value = false
      loadingMore.value = false
    }
  }
}

watch(q, () => {
  clearTimeout(searchTimer)
  searchTimer = setTimeout(() => load(), 250)
})

async function sendBack(it) {
  undoing[it.id] = true
  error.value = ''
  try {
    await undoAccepted(it.id)
    confirming.value = null
    sentBack.value = fileName(it.destination)
    emit('changed')
    await load()
  } catch (e) {
    error.value = `${fileName(it.destination)}: ${e.message || 'Could not send it back.'}`
  } finally {
    delete undoing[it.id]
  }
}

defineExpose({ reload: () => load() })

onMounted(() => load())
onUnmounted(() => clearTimeout(searchTimer))
</script>

<template>
  <div class="activity">
    <p class="hint">
      What docifier filed recently, newest first. If a document ended up in the wrong place,
      <b>send it back</b>: it returns to your input folder under the name it arrived with and
      waits in the review queue, where you can pick the right folder.
    </p>

    <div class="search">
      <input
        v-model="q"
        type="search"
        placeholder="Search by name, folder, type, date or summary…"
        aria-label="Search recently filed documents"
        spellcheck="false"
      />
      <span v-if="!loading" class="count">
        {{ total }} {{ q.trim() ? 'match' + (total === 1 ? '' : 'es') : 'filed' }}
      </span>
    </div>

    <p v-if="error" class="load-error">{{ error }}</p>
    <p v-if="sentBack" class="success" role="status">
      <b>{{ sentBack }}</b> is back in the
      <RouterLink :to="{ name: 'queue' }">review queue</RouterLink>.
      <button type="button" class="link" @click="sentBack = ''">Dismiss</button>
    </p>

    <div v-if="loading" class="card skeleton" />

    <div v-else-if="!items.length" class="card empty">
      <template v-if="q.trim()">Nothing filed matches “{{ q.trim() }}”.</template>
      <template v-else>Nothing has been filed through docifier yet.</template>
    </div>

    <template v-else>
      <section v-for="g in groups" :key="g.key" class="day">
        <h3>{{ g.label }}</h3>
        <ul class="card list">
          <li v-for="it in g.items" :key="it.id" class="item">
            <div class="main">
              <div class="title">
                <span class="name mono">{{ fileName(it.destination) }}</span>
                <span v-if="isLow(it)" class="low" :title="`The suggestion was only ${Math.round(it.confidence * 100)}% sure`">
                  low confidence
                </span>
              </div>
              <button
                type="button"
                class="folder mono"
                :title="'Show in the archive browser below'"
                @click="emit('reveal', { path: it.destination, preview: false })"
              >
                <Icon name="folder" :size="14" /> {{ folderOf(it.destination) || 'Archive root' }}
              </button>
              <p v-if="it.summary" class="summary">{{ it.summary }}</p>
              <p class="meta">
                <span :title="formatDateTime(it.acceptedAt)">{{ formatTime(it.acceptedAt) }}</span>
                <template v-if="it.docType"> · {{ it.docType }}</template>
                <template v-if="it.docDate"> · dated {{ it.docDate }}</template>
                · arrived as <span class="mono">{{ it.originalName }}</span>
              </p>
            </div>

            <div class="buttons">
              <button
                v-if="isPdf(it.destination)"
                type="button"
                class="btn btn-sm"
                @click="emit('reveal', { path: it.destination, preview: true })"
              >View</button>
              <button
                type="button"
                class="btn btn-sm"
                :disabled="!!undoing[it.id]"
                @click="confirming = confirming === it.id ? null : it.id"
              >Send back…</button>
            </div>

            <div v-if="confirming === it.id" class="confirm">
              <p>
                Move <b class="mono">{{ fileName(it.destination) }}</b> out of
                <span class="mono">{{ folderOf(it.destination) || 'the archive root' }}</span>, back to your
                input folder as <span class="mono">{{ it.originalName }}</span>, and into the review queue?
                docifier also forgets this filing, so it doesn't learn from it.
              </p>
              <div class="confirm-actions">
                <button type="button" class="btn btn-sm" :disabled="!!undoing[it.id]" @click="confirming = null">Cancel</button>
                <button type="button" class="btn btn-sm btn-primary" :disabled="!!undoing[it.id]" @click="sendBack(it)">
                  {{ undoing[it.id] ? 'Sending back…' : 'Send back to review' }}
                </button>
              </div>
            </div>
          </li>
        </ul>
      </section>

      <button
        v-if="total > items.length"
        type="button"
        class="btn btn-sm more"
        :disabled="loadingMore"
        @click="load({ more: true })"
      >
        {{ loadingMore ? 'Loading…' : `Show more (${total - items.length} older)` }}
      </button>
    </template>
  </div>
</template>

<style scoped>
.hint {
  color: var(--text-muted);
  font-size: 0.85rem;
  margin: -0.3rem 0 0.9rem;
  max-width: 70ch;
}

.search {
  display: flex;
  align-items: center;
  gap: 0.8rem;
  margin-bottom: 0.9rem;
}

.search input {
  flex: 1;
  min-width: 0;
  padding: 0.5rem 0.7rem;
  border-radius: var(--radius-sm);
  border: 1px solid var(--border);
  background: var(--surface);
  color: var(--text);
  font: inherit;
  font-size: 0.88rem;
}

.search input:focus {
  outline: none;
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft);
}

.count {
  flex: none;
  color: var(--text-faint);
  font-size: 0.8rem;
  white-space: nowrap;
}

.load-error {
  color: var(--danger);
  background: var(--danger-soft);
  border: 1px solid var(--danger-border);
  border-radius: var(--radius-sm);
  padding: 0.6rem 0.9rem;
  font-size: 0.88rem;
  margin: 0 0 0.9rem;
}

.success {
  color: var(--text);
  background: var(--success-soft);
  border: 1px solid var(--success);
  border-radius: var(--radius-sm);
  padding: 0.6rem 0.9rem;
  font-size: 0.88rem;
  margin: 0 0 0.9rem;
}

.link {
  border: none;
  background: none;
  padding: 0;
  margin-left: 0.4rem;
  color: var(--text-muted);
  font: inherit;
  text-decoration: underline;
  cursor: pointer;
}

.skeleton {
  height: 160px;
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

.empty {
  padding: 1rem 1.1rem;
  color: var(--text-faint);
  font-size: 0.88rem;
}

.day + .day {
  margin-top: 1rem;
}

.day h3 {
  margin: 0 0 0.45rem;
  font-size: 0.78rem;
  font-weight: 650;
  letter-spacing: 0.03em;
  text-transform: uppercase;
  color: var(--text-muted);
}

.list {
  list-style: none;
  margin: 0;
  padding: 0;
  overflow: hidden;
}

.item {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: 0.6rem 1rem;
  padding: 0.75rem 1rem;
}

.item + .item {
  border-top: 1px solid var(--border);
}

.main {
  flex: 1 1 18rem;
  min-width: 0;
}

.title {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 0.2rem 0.5rem;
}

.name {
  font-size: 0.88rem;
  font-weight: 600;
  overflow-wrap: anywhere;
}

.low {
  padding: 0.05rem 0.45rem;
  border-radius: 999px;
  background: var(--warning-soft);
  color: var(--warning);
  font-size: 0.7rem;
  font-weight: 650;
  white-space: nowrap;
}

.folder {
  display: inline-block;
  max-width: 100%;
  margin-top: 0.15rem;
  padding: 0;
  border: none;
  background: none;
  color: var(--accent);
  font-size: 0.8rem;
  text-align: left;
  overflow-wrap: anywhere;
  cursor: pointer;
}

.folder:hover {
  text-decoration: underline;
}

.summary {
  margin: 0.3rem 0 0;
  color: var(--text-muted);
  font-size: 0.82rem;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.meta {
  margin: 0.3rem 0 0;
  color: var(--text-faint);
  font-size: 0.76rem;
  overflow-wrap: anywhere;
}

.buttons {
  flex: none;
  display: flex;
  gap: 0.4rem;
}

.confirm {
  flex: 1 0 100%;
  padding: 0.7rem 0.9rem;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface-muted);
  font-size: 0.84rem;
}

.confirm p {
  margin: 0 0 0.6rem;
}

.confirm-actions {
  display: flex;
  justify-content: flex-end;
  flex-wrap: wrap;
  gap: 0.4rem;
}

.more {
  margin-top: 0.8rem;
}

.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}
</style>
