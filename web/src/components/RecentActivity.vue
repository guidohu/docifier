<script setup>
// The documents docifier filed most recently, newest first and searchable,
// so one that went into the wrong place can be found again: shown in its
// folder, opened, or sent back to the review queue to be filed again.
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { fetchAccepted, undoAccepted } from '../api.js'
import { day, formatDateTime, formatTime } from '../time.js'
import Icon from './Icon.vue'
import ArchivePath from './ArchivePath.vue'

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
      Everything Docifier filed, newest first. Filed something in the wrong place?
      <b>Send it back</b> and it returns to your Inbox to be filed again.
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

    <p v-if="error" class="alert alert-danger">{{ error }}</p>
    <p v-if="sentBack" class="alert alert-success" role="status">
      <b>{{ sentBack }}</b> is back in your
      <RouterLink :to="{ name: 'inbox' }">Inbox</RouterLink>.
      <button type="button" class="link" @click="sentBack = ''">Dismiss</button>
    </p>

    <div v-if="loading" class="skeleton" style="height: 160px" />

    <div v-else-if="!items.length" class="card empty-state">
      <template v-if="q.trim()">Nothing filed matches “{{ q.trim() }}”.</template>
      <template v-else>Nothing has been filed through Docifier yet.</template>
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
                <Icon name="folder" :size="14" /> <ArchivePath :path="folderOf(it.destination)" />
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
                <ArchivePath class="mono" :path="folderOf(it.destination)" /> and back
                into your Inbox (as <span class="mono">{{ it.originalName }}</span>)? Docifier also forgets this
                filing, so it doesn't learn from it.
              </p>
              <div class="confirm-actions">
                <button type="button" class="btn btn-sm" :disabled="!!undoing[it.id]" @click="confirming = null">Cancel</button>
                <button type="button" class="btn btn-sm btn-primary" :disabled="!!undoing[it.id]" @click="sendBack(it)">
                  {{ undoing[it.id] ? 'Sending back…' : 'Send back to Inbox' }}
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



.count {
  flex: none;
  color: var(--text-faint);
  font-size: 0.8rem;
  white-space: nowrap;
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

</style>
