<script setup>
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { fetchArchiveStatus, triggerArchiveSync } from '../api.js'
import ArchiveBrowser from '../components/ArchiveBrowser.vue'
import NoFolders from '../components/NoFolders.vue'
import { settingsState } from '../settingsStore.js'

const status = ref(null)
const loading = ref(true)
const error = ref('')
let timer = null

const percent = computed(() => {
  if (!status.value || !status.value.total) return 0
  return Math.round((status.value.done / status.value.total) * 100)
})

async function load() {
  try {
    status.value = await fetchArchiveStatus()
    error.value = ''
    syncPolling()
  } catch (e) {
    error.value = e.message || 'Failed to load archive status.'
  } finally {
    loading.value = false
  }
}

function syncPolling() {
  const shouldPoll = status.value?.running
  if (shouldPoll && !timer) {
    timer = setInterval(load, 1200)
  } else if (!shouldPoll && timer) {
    clearInterval(timer)
    timer = null
  }
}

async function rescan() {
  error.value = ''
  try {
    status.value = await triggerArchiveSync()
    syncPolling()
  } catch (e) {
    error.value = e.message || 'Failed to start re-scan.'
  }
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
      filed in your archive, not from anything in the upload folder.
    </p>

    <p v-if="error" class="load-error">{{ error }}</p>

    <div v-if="loading" class="card skeleton" />

    <div v-else-if="status" class="card stat-card">
      <div class="row">
        <span class="label">Archive root</span>
        <code>{{ status.archive }}</code>
      </div>

      <div class="count">
        <span class="count-num">{{ status.catalogCount }}</span>
        <span class="label">documents indexed</span>
      </div>

      <div v-if="status.running" class="progress-block">
        <div class="label">
          Indexing in progress&hellip; {{ status.done }} / {{ status.total }}
        </div>
        <div class="progress"><div :style="{ width: percent + '%' }" /></div>
      </div>

      <template v-else>
        <button class="btn btn-primary" @click="rescan">Re-scan archive now</button>
        <p v-if="status.hasRunOnce" class="label last-run">
          Last run finished {{ status.finishedAt }} &middot; added {{ status.lastAdded }} new document(s)
          <span v-if="status.lastErr" class="err-inline">— {{ status.lastErr }}</span>
        </p>
      </template>
    </div>

    <p class="footnote">
      Scans the archive root for files not yet indexed and adds them, using each file's
      path and name as the training signal for future suggestions. Run it again any time
      you've added or reorganized files directly in the archive outside of this app.
    </p>

    <h2 class="section-title">Browse archive</h2>
    <ArchiveBrowser v-if="status?.archive" />
    <p v-else-if="!loading" class="footnote">Set an archive folder in Settings to browse it here.</p>
    </template>
  </div>
</template>

<style scoped>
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

.count {
  display: flex;
  align-items: baseline;
  gap: 0.5rem;
  margin-bottom: 1.2rem;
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
