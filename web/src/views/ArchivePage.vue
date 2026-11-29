<script setup>
import { computed, nextTick, onMounted, onUnmounted, ref } from 'vue'
import { controlArchiveIndexing, fetchArchiveStatus, indexArchive, scanArchive } from '../api.js'
import ArchiveBrowser from '../components/ArchiveBrowser.vue'
import NoFolders from '../components/NoFolders.vue'
import RecentActivity from '../components/RecentActivity.vue'
import { settingsState } from '../settingsStore.js'

const status = ref(null)
const loading = ref(true)
const error = ref('')
const confirmFull = ref(false)
let timer = null
const browser = ref(null)
const browserSection = ref(null)

// Shows a recently filed document in the archive browser (and opens it).
async function reveal({ path, preview }) {
  browserSection.value?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  await nextTick()
  browser.value?.reveal(path, { preview })
}

// Keeps the browser's index dots current while documents get indexed,
// without moving the user away from where they are: at most every few
// seconds while it runs, and once more when a run or a scan is over.
let lastBrowserRefresh = 0
function refreshBrowserIfIndexChanged(before, now) {
  if (!before || !now) return
  const finished = (before.running && !now.running) || (before.scanning && !now.scanning)
  const changed = before.catalogCount !== now.catalogCount || before.done !== now.done
  if (!finished && !(changed && Date.now() - lastBrowserRefresh > 3000)) return
  lastBrowserRefresh = Date.now()
  browser.value?.refresh()
}

// A document was sent back out of the archive.
function archiveChanged() {
  browser.value?.refresh()
  load()
}

const percent = computed(() => {
  if (!status.value || !status.value.total) return 0
  return Math.round((status.value.done / status.value.total) * 100)
})

async function load() {
  try {
    const before = status.value
    status.value = await fetchArchiveStatus()
    error.value = ''
    syncPolling()
    refreshBrowserIfIndexChanged(before, status.value)
  } catch (e) {
    error.value = e.message || 'Failed to load archive status.'
  } finally {
    loading.value = false
  }
}

function syncPolling() {
  const shouldPoll = status.value?.running || status.value?.scanning
  if (shouldPoll && !timer) {
    timer = setInterval(load, 1200)
  } else if (!shouldPoll && timer) {
    clearInterval(timer)
    timer = null
  }
}

// Runs a server call that returns the new status, and keeps it up to date.
async function act(call, failure) {
  error.value = ''
  try {
    status.value = await call()
    syncPolling()
  } catch (e) {
    error.value = e.message || failure
  }
}

const rescan = () => act(scanArchive, 'Failed to scan the archive.')
const indexMissing = () => act(() => indexArchive('missing'), 'Failed to start indexing.')
const pause = () => act(() => controlArchiveIndexing('pause'), 'Failed to pause.')
const resume = () => act(() => controlArchiveIndexing('resume'), 'Failed to resume.')
const stop = () => act(() => controlArchiveIndexing('stop'), 'Failed to stop.')
// Starts the stopped indexing again, as it was: a full re-index starts over.
const restart = () =>
  act(() => indexArchive(status.value?.stoppedFull ? 'full' : 'missing'), 'Failed to restart indexing.')
function fullReindex() {
  confirmFull.value = false
  return act(() => indexArchive('full'), 'Failed to start the re-index.')
}

// The archive page needs an archive folder (an upload folder is not required).
const noArchive = computed(() => settingsState.archives.length === 0)

onMounted(() => {
  if (noArchive.value) {
    loading.value = false
    return
  }
  load()
})
onUnmounted(() => timer && clearInterval(timer))
</script>

<template>
  <div>
    <h1>Archive</h1>
    <NoFolders v-if="noArchive" detail="Add at least one archive folder in Settings: the folder where your documents are already filed. It is what suggestions are based on." />
    <template v-else>
    <p class="subtitle">
      This is the index the app suggests destinations from — built from the files already
      filed in your archive, not from anything in your input folders.
    </p>

    <p v-if="error" class="load-error">{{ error }}</p>

    <div v-if="loading" class="card skeleton" />

    <div v-else-if="status" class="card stat-card">
      <div v-if="status.stopped" class="stopped" role="status">
        <div>
          <strong>Indexing is stopped.</strong>
          You stopped {{ status.stoppedFull ? 'the full re-index' : 'indexing' }} on {{ status.stoppedAt }}.
          docifier won't index the archive on its own until you start it again, not even after a
          restart<template v-if="status.scanned && status.notIndexed > 0"> —
          {{ status.notIndexed }} document(s) are not indexed yet</template>.
          <template v-if="status.stoppedFull"> Restarting reads every document again from the start.</template>
        </div>
        <button class="btn btn-primary" @click="restart">
          {{ status.stoppedFull ? 'Restart full re-index' : 'Restart indexing' }}
        </button>
      </div>

      <div class="row">
        <span class="label">Archive root</span>
        <code>{{ status.archive }}</code>
      </div>

      <div v-if="status.scanned" class="counts">
        <div class="count">
          <span class="count-num">{{ status.indexed }}</span>
          <span class="label">indexed</span>
        </div>
        <div class="count">
          <span class="count-num" :class="{ warn: status.notIndexed > 0 }">{{ status.notIndexed }}</span>
          <span class="label">not indexed</span>
        </div>
        <div class="count">
          <span class="count-num muted">{{ status.files }}</span>
          <span class="label">documents in the archive</span>
        </div>
      </div>
      <div v-else class="count">
        <span class="count-num">{{ status.catalogCount }}</span>
        <span class="label">documents indexed &middot; scan the archive to see how many are missing</span>
      </div>
      <p v-if="status.scanned && status.nameOnly" class="label name-only">
        {{ status.nameOnly }} of the indexed documents are known by their name only, because
        no text could be read from them.
      </p>

      <div v-if="status.running" class="progress-block">
        <div class="label">
          <template v-if="status.paused">
            {{ status.pausing ? 'Pausing after the current document' : 'Paused' }}
          </template>
          <template v-else>
            {{ status.full ? 'Re-indexing everything' : 'Indexing' }} in progress&hellip;
          </template>
          {{ status.done }} / {{ status.total }}
        </div>
        <div class="progress" :class="{ paused: status.paused }"><div :style="{ width: percent + '%' }" /></div>
        <div class="actions">
          <button v-if="!status.paused" class="btn" @click="pause">Pause</button>
          <button v-else class="btn btn-primary" @click="resume">Resume</button>
          <button class="btn" @click="stop">Stop</button>
        </div>
      </div>

      <template v-else>
        <div class="actions">
          <button class="btn" :disabled="status.scanning" @click="rescan">
            {{ status.scanning ? 'Scanning…' : 'Scan archive' }}
          </button>
          <button
            class="btn btn-primary"
            :disabled="status.scanning || (status.scanned && status.notIndexed === 0 && !status.nameOnly)"
            @click="indexMissing"
          >
            Index missing documents
          </button>
          <button class="btn" :disabled="status.scanning" @click="confirmFull = true">Full re-index</button>
        </div>
        <div v-if="confirmFull" class="confirm">
          <p>
            This reads every document in the archive again, which can take a long time for a
            large archive. Suggestions keep working from the current index meanwhile, and you
            can pause it. Continue?
          </p>
          <div class="actions">
            <button class="btn btn-primary" @click="fullReindex">Start full re-index</button>
            <button class="btn" @click="confirmFull = false">Cancel</button>
          </div>
        </div>
        <p v-if="status.scanErr" class="label last-run err-inline">Scan failed: {{ status.scanErr }}</p>
        <p v-else-if="status.scannedAt" class="label last-run">Archive last scanned {{ status.scannedAt }}</p>
        <p v-if="status.hasRunOnce" class="label last-run">
          <template v-if="status.lastStopped">Last run was stopped {{ status.finishedAt }}</template>
          <template v-else>Last run finished {{ status.finishedAt }}</template>
          &middot; read {{ status.lastDone }} document(s), {{ status.lastAdded }} of them new
          <span v-if="status.lastErr" class="err-inline">— {{ status.lastErr }}</span>
        </p>
      </template>
    </div>

    <p class="footnote">
      <b>Scan</b> lists the archive to update the numbers above; it changes nothing.
      <b>Index missing documents</b> reads the ones not indexed yet. <b>Full re-index</b> reads
      everything again, e.g. after changing the embedding model. Scan again whenever you've added
      or reorganized files directly in the archive outside of this app.
    </p>

    <h2 class="section-title">Recent activity</h2>
    <RecentActivity @reveal="reveal" @changed="archiveChanged" />

    <h2 ref="browserSection" class="section-title">Browse archive</h2>
    <ArchiveBrowser v-if="status?.archive" ref="browser" />
    <p v-else-if="!loading" class="footnote">Set an archive folder in Settings to browse it here.</p>
    </template>
  </div>
</template>

<style scoped>
.stopped {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 0.8rem 1rem;
  padding: 0.8rem 1rem;
  margin-bottom: 1rem;
  border: 1px solid var(--warning);
  border-radius: var(--radius-sm);
  background: var(--warning-soft);
  font-size: 0.88rem;
}

.stopped > div {
  flex: 1 1 22rem;
}

.stopped .btn {
  flex: none;
}

.subtitle {
  color: var(--text-muted);
  font-size: 0.92rem;
  margin: 0.4rem 0 1.6rem;
  max-width: 60ch;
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
  height: 180px;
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

.stat-card {
  padding: 1.4rem 1.5rem;
}

.row {
  display: flex;
  align-items: baseline;
  gap: 0.6rem;
  margin-bottom: 1rem;
  flex-wrap: wrap;
}

.label {
  color: var(--text-muted);
  font-size: 0.82rem;
}

.counts {
  display: flex;
  gap: 2.2rem;
  flex-wrap: wrap;
  margin-bottom: 1.2rem;
}

.count {
  display: flex;
  align-items: baseline;
  gap: 0.5rem;
  margin-bottom: 0.4rem;
}

.counts .count {
  margin-bottom: 0;
}

.count-num.warn {
  color: var(--danger);
}

.count-num.muted {
  color: var(--text-muted);
}

.name-only {
  margin: 0 0 1.2rem;
}

.actions {
  display: flex;
  gap: 0.6rem;
  flex-wrap: wrap;
  margin-top: 1rem;
}

.confirm {
  margin-top: 1rem;
  padding: 0.8rem 1rem;
  background: var(--surface-muted);
  border-radius: var(--radius-sm);
  font-size: 0.88rem;
  max-width: 60ch;
}

.confirm p {
  margin: 0;
}

.progress.paused > div {
  background: var(--text-faint);
}

.count-num {
  font-size: 2rem;
  font-weight: 700;
  letter-spacing: -0.02em;
}

.progress-block .label {
  margin-bottom: 0.5rem;
}

.progress {
  background: var(--surface-muted);
  border-radius: 999px;
  height: 8px;
  overflow: hidden;
}

.progress > div {
  background: var(--accent);
  height: 100%;
  transition: width 0.3s ease;
}

.last-run {
  margin-top: 0.9rem;
}

.err-inline {
  color: var(--danger);
}

.footnote {
  color: var(--text-faint);
  font-size: 0.82rem;
  max-width: 64ch;
  margin-top: 1.5rem;
}

.section-title {
  font-size: 1.1rem;
  margin: 2rem 0 0.9rem;
}
</style>
