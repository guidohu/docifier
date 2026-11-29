<script setup>
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { controlArchiveIndexing, fetchArchiveStatus, indexArchive, scanArchive } from '../api.js'
import ArchiveBrowser from '../components/ArchiveBrowser.vue'
import Icon from '../components/Icon.vue'
import IndexingDetails from '../components/IndexingDetails.vue'
import RecentActivity from '../components/RecentActivity.vue'
import SetupChecklist from '../components/SetupChecklist.vue'
import { settingsState } from '../settingsStore.js'
import { setIndexStatus, statusState } from '../statusStore.js'
import { confirmDialog, toast } from '../ui.js'

const route = useRoute()
const router = useRouter()

const status = ref(null)
const loading = ref(true)
const error = ref('')
let timer = null
const browser = ref(null)

// The step-by-step view of the document being indexed; remembered per browser.
const detailsKey = 'docifier.indexingDetails'
const showDetails = ref(readDetailsPref())
function readDetailsPref() {
  try {
    return localStorage.getItem(detailsKey) === '1'
  } catch {
    return false
  }
}
function toggleDetails() {
  showDetails.value = !showDetails.value
  try {
    localStorage.setItem(detailsKey, showDetails.value ? '1' : '0')
  } catch {
    // Not remembered, then.
  }
}

// Browse (default) or Recently filed, kept in the address.
const tab = computed(() => (route.query.tab === 'recent' ? 'recent' : 'browse'))
function setTab(t) {
  router.replace({ query: { ...route.query, tab: t === 'browse' ? undefined : t } })
}

// Shows a recently filed document in the browser (and opens it).
async function reveal({ path, preview }) {
  setTab('browse')
  await nextTick()
  await nextTick()
  browser.value?.reveal(path, { preview })
}

// Keeps the browser's index marks current while documents get indexed.
let lastBrowserRefresh = 0
function refreshBrowserIfIndexChanged(before, now) {
  if (!before || !now) return
  const finished = (before.running && !now.running) || (before.scanning && !now.scanning)
  const changed = before.catalogCount !== now.catalogCount || before.done !== now.done
  if (!finished && !(changed && Date.now() - lastBrowserRefresh > 3000)) return
  lastBrowserRefresh = Date.now()
  browser.value?.refresh()
}

function archiveChanged() {
  browser.value?.refresh()
  load()
}

const pct = (a, b) => (b ? Math.round((a / b) * 100) : 0)

// The headline: how much of the archive is indexed.
const coverage = computed(() => {
  const s = status.value
  if (!s) return null
  if (s.running) return { done: s.done, total: s.total, pct: pct(s.done, s.total), running: true }
  if (s.scanned) return { done: s.indexed, total: s.files, pct: pct(s.indexed, s.files) }
  return null
})

// One sentence about what is going on, and what (if anything) to do.
const archiveWord = computed(() => (settingsState.archives.length > 1 ? 'your archives' : 'your archive'))

const ollamaDown = computed(() => statusState.engines.ollama && !statusState.engines.ollama.ok)

const state = computed(() => {
  const s = status.value
  if (!s) return null
  if (ollamaDown.value && (s.running || s.notIndexed > 0 || !s.catalogCount)) {
    return { tone: 'err', text: "Indexing needs the language model server, which isn't reachable right now. It continues once the server is back." }
  }
  if (s.running && s.paused) return { tone: 'warn', text: s.pausing ? 'Pausing after the current document…' : 'Paused. Suggestions keep using what is indexed so far.' }
  if (s.running) return { tone: 'info', text: `${s.full ? 'Rebuilding the index' : 'Indexing'} — reading document ${s.done + 1 > s.total ? s.total : s.done + 1} of ${s.total}. You can keep working meanwhile.` }
  if (s.scanning) return { tone: 'info', text: `Checking ${archiveWord.value} for new or changed documents…` }
  if (s.stopped) return { tone: 'warn', text: `Stopped on ${s.stoppedAt}. Docifier won't index on its own until you start it again.` }
  if (s.scanErr) return { tone: 'err', text: `Couldn't check ${archiveWord.value}: ${s.scanErr}` }
  if (s.scanned && s.notIndexed > 0) return { tone: 'warn', text: `${s.notIndexed.toLocaleString()} document${s.notIndexed === 1 ? ' is' : 's are'} not indexed yet, so suggestions can't learn from ${s.notIndexed === 1 ? 'it' : 'them'}.` }
  if (s.scanned) return { tone: 'ok', text: 'Everything is indexed. New documents you file through Docifier are added automatically.' }
  return { tone: '', text: `${(s.catalogCount ?? 0).toLocaleString()} documents indexed.` }
})

async function load() {
  try {
    const before = status.value
    status.value = await fetchArchiveStatus()
    setIndexStatus(status.value)
    error.value = ''
    syncPolling()
    refreshBrowserIfIndexChanged(before, status.value)
  } catch (e) {
    error.value = e.message || "Couldn't load the archive status."
  } finally {
    loading.value = false
  }
}

function syncPolling() {
  const shouldPoll = status.value?.running || status.value?.scanning
  if (shouldPoll && !timer) timer = setInterval(load, 1200)
  else if (!shouldPoll && timer) {
    clearInterval(timer)
    timer = null
  }
}

async function act(call, failure) {
  error.value = ''
  try {
    status.value = await call()
    setIndexStatus(status.value)
    syncPolling()
  } catch (e) {
    error.value = e.message || failure
  }
}

const check = () => act(scanArchive, "Couldn't check the archive.")
const indexMissing = () => act(() => indexArchive('missing'), "Couldn't start indexing.")
const pause = () => act(() => controlArchiveIndexing('pause'), "Couldn't pause.")
const resume = () => act(() => controlArchiveIndexing('resume'), "Couldn't resume.")
async function stop() {
  const ok = await confirmDialog({
    title: 'Stop indexing?',
    message: 'What is indexed so far stays. Docifier then won\'t index on its own — not even after a restart — until you start it again.',
    confirmLabel: 'Stop indexing',
  })
  if (ok) await act(() => controlArchiveIndexing('stop'), "Couldn't stop.")
}
const restart = () => act(() => indexArchive(status.value?.stoppedFull ? 'full' : 'missing'), "Couldn't start indexing.")

async function rebuild() {
  const ok = await confirmDialog({
    title: 'Rebuild the whole index?',
    message: `Every document in ${archiveWord.value} is read again, OCR included. Only needed after changing the embedding model, or if suggestions seem off.`,
    details: ['For a large archive this can take hours.', 'Suggestions keep working from the current index meanwhile.', 'You can pause or stop it at any time.'],
    confirmLabel: 'Rebuild index',
  })
  if (ok) {
    await act(() => indexArchive('full'), "Couldn't start the rebuild.")
    if (!error.value) toast('Rebuilding the index in the background.', { tone: 'info' })
  }
}

const noArchive = computed(() => settingsState.archives.length === 0)

onMounted(async () => {
  if (noArchive.value) {
    loading.value = false
    return
  }
  await load()
  // Never checked since docifier started: check now, so the numbers mean
  // something without the user having to ask. It only lists the archive.
  const s = status.value
  if (s && !s.scanned && !s.scanning && !s.running) check()
})
onUnmounted(() => timer && clearInterval(timer))
watch(tab, () => error.value && (error.value = ''))
</script>

<template>
  <div>
    <div class="page-header">
      <div>
        <h1>Archives</h1>
        <p>
          Your filed documents<template v-if="settingsState.archives.length > 1"> in {{ settingsState.archives.length }} archives</template>,
          and how much of them Docifier has read to make its suggestions.
          <RouterLink :to="{ name: 'settings', params: { section: 'archives' } }">Manage archives</RouterLink>
        </p>
      </div>
    </div>

    <SetupChecklist v-if="noArchive" />

    <template v-else>
      <p v-if="error" class="alert alert-danger"><Icon name="alert" /><span class="alert-body">{{ error }}</span></p>

      <div v-if="loading" class="skeleton" style="height: 150px" />

      <section v-else-if="status" class="card index-card">
        <div class="index-top">
          <div class="index-figure">
            <span class="label">Search index</span>
            <template v-if="coverage">
              <span class="big">{{ coverage.done.toLocaleString() }} <span class="of">of {{ coverage.total.toLocaleString() }}</span></span>
              <span class="label">documents {{ coverage.running ? 'in this run' : 'indexed' }}</span>
            </template>
            <template v-else>
              <span class="big">{{ (status.catalogCount ?? 0).toLocaleString() }}</span>
              <span class="label">documents indexed</span>
            </template>
          </div>

          <div class="index-actions">
            <template v-if="status.running">
              <button v-if="!status.paused" type="button" class="btn" @click="pause"><Icon name="pause" /> Pause</button>
              <button v-else type="button" class="btn btn-primary" @click="resume"><Icon name="play" /> Resume</button>
              <button type="button" class="btn btn-ghost" @click="stop"><Icon name="stop" /> Stop</button>
            </template>
            <template v-else-if="status.stopped">
              <button type="button" class="btn btn-primary" @click="restart">
                <Icon name="play" /> {{ status.stoppedFull ? 'Restart rebuild' : 'Start indexing' }}
              </button>
            </template>
            <template v-else>
              <button
                v-if="status.scanned && (status.notIndexed > 0 || status.nameOnly)"
                type="button"
                class="btn btn-primary"
                :disabled="status.scanning"
                @click="indexMissing"
              >
                <Icon name="play" /> Index {{ status.notIndexed > 0 ? `${status.notIndexed.toLocaleString()} new document${status.notIndexed === 1 ? '' : 's'}` : 'missing text' }}
              </button>
              <button type="button" class="btn" :disabled="status.scanning" @click="check">
                <Icon name="refresh" :spin="status.scanning" /> {{ status.scanning ? 'Checking…' : 'Check for changes' }}
              </button>
            </template>
          </div>
        </div>

        <div v-if="coverage" class="progress index-bar" :class="{ paused: status.paused }">
          <div :style="{ width: coverage.pct + '%' }" />
        </div>

        <p v-if="state" class="state" :class="'state-' + state.tone">
          <Icon :name="state.tone === 'ok' ? 'check-circle' : state.tone === 'err' || state.tone === 'warn' ? 'alert' : 'info'" />
          <span class="state-text">{{ state.text }}</span>
          <button
            v-if="status.running"
            type="button"
            class="link-btn details-toggle"
            :aria-expanded="showDetails"
            aria-controls="indexing-details"
            @click="toggleDetails"
          >
            {{ showDetails ? 'Hide details' : 'Details' }}
            <Icon name="chevron-down" :size="14" class="chev" :class="{ open: showDetails }" />
          </button>
        </p>

        <IndexingDetails
          v-if="status.running && showDetails"
          id="indexing-details"
          :file="status.file"
          :paused="status.paused"
        />

        <div class="index-foot">
          <span class="faint">
            <template v-if="status.scannedAt && !status.scanning">Last checked {{ status.scannedAt }}</template>
            <template v-if="status.hasRunOnce && !status.running">
              <template v-if="status.scannedAt"> · </template>
              last run {{ status.lastStopped ? 'stopped' : 'finished' }} {{ status.finishedAt }}, {{ status.lastAdded }} new
            </template>
            <template v-if="status.nameOnly"> · {{ status.nameOnly }} known by name only (no readable text)</template>
          </span>
          <button v-if="!status.running && !status.scanning" type="button" class="link-btn small" @click="rebuild">Rebuild index…</button>
        </div>
        <p v-if="status.lastErr && !status.running" class="error-text small clamp" :title="status.lastErr">Last run: {{ status.lastErr }}</p>
      </section>

      <nav class="tabs archive-tabs" aria-label="Archive views">
        <button type="button" class="tab" :class="{ active: tab === 'browse' }" @click="setTab('browse')">
          <Icon name="folder" /> Browse
        </button>
        <button type="button" class="tab" :class="{ active: tab === 'recent' }" @click="setTab('recent')">
          <Icon name="undo" /> Recently filed
        </button>
      </nav>

      <ArchiveBrowser v-if="tab === 'browse' && status?.archive" ref="browser" />
      <RecentActivity v-else-if="tab === 'recent'" @reveal="reveal" @changed="archiveChanged" />
    </template>
  </div>
</template>

<style scoped>
.index-card {
  padding: 1.3rem 1.5rem 1.1rem;
  margin-bottom: 1.8rem;
}

.index-top {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: 1rem;
  flex-wrap: wrap;
}

.index-figure {
  display: flex;
  flex-direction: column;
}

.label {
  color: var(--text-muted);
  font-size: 0.8rem;
}

.index-figure .label:first-child {
  text-transform: uppercase;
  letter-spacing: 0.05em;
  font-size: 0.7rem;
  font-weight: 650;
  color: var(--text-faint);
}

.big {
  font-size: 1.9rem;
  font-weight: 700;
  letter-spacing: -0.02em;
  line-height: 1.15;
  font-variant-numeric: tabular-nums;
}

.of {
  font-size: 1.1rem;
  font-weight: 500;
  color: var(--text-muted);
}

.index-actions {
  display: flex;
  gap: 0.5rem;
  flex-wrap: wrap;
}

.index-bar {
  margin-top: 1rem;
  height: 8px;
}

.state {
  display: flex;
  align-items: flex-start;
  gap: 0.5rem;
  margin: 0.9rem 0 0;
  font-size: 0.88rem;
}

.state .icon {
  margin-top: 0.15rem;
}

.state-text {
  flex: 1;
}

.details-toggle {
  display: inline-flex;
  align-items: center;
  gap: 0.2rem;
  flex: none;
  font-size: 0.84rem;
  white-space: nowrap;
}

.state .details-toggle .icon {
  margin-top: 0;
  color: inherit;
}

.chev {
  transition: transform 0.15s;
}

.chev.open {
  transform: rotate(180deg);
}

.state-ok .icon {
  color: var(--success);
}

.state-warn .icon {
  color: var(--warning);
}

.state-err .icon {
  color: var(--danger);
}

.state-info .icon {
  color: var(--accent);
}

.index-foot {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  gap: 1rem;
  flex-wrap: wrap;
  margin-top: 0.9rem;
  padding-top: 0.75rem;
  border-top: 1px solid var(--border);
  font-size: 0.78rem;
}

.small {
  font-size: 0.78rem;
}

.clamp {
  margin-top: 0.4rem;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.archive-tabs .tab .icon {
  opacity: 0.8;
}
</style>
