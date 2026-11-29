<script setup>
// The index built from the user's archive: how big it is, and a way to purge
// it (which starts a full re-index).
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { RouterLink } from 'vue-router'
import { fetchArchiveStatus, purgeIndex } from '../api.js'

const status = ref(null)
const error = ref('')
const confirming = ref(false)
const purging = ref(false)
const purged = ref(false)
let timer = null

const units = ['bytes', 'KB', 'MB', 'GB', 'TB']
const size = computed(() => {
  const bytes = status.value?.catalogBytes ?? 0
  const exact = `${bytes.toLocaleString()} bytes`
  if (bytes < 1024) return { short: exact, exact: '' }
  let n = bytes
  let u = 0
  while (n >= 1024 && u < units.length - 1) {
    n /= 1024
    u++
  }
  return { short: `${n.toFixed(n < 10 ? 1 : 0)} ${units[u]}`, exact }
})

async function load() {
  try {
    status.value = await fetchArchiveStatus()
    error.value = ''
  } catch (e) {
    error.value = e.message || 'Failed to load the index size.'
  }
  syncPolling()
}

// Keeps the numbers current while indexing is running.
function syncPolling() {
  const running = !!status.value?.running
  if (running && !timer) timer = setInterval(load, 2000)
  else if (!running && timer) {
    clearInterval(timer)
    timer = null
  }
}

async function purge() {
  purging.value = true
  error.value = ''
  try {
    status.value = await purgeIndex()
    confirming.value = false
    purged.value = true
    syncPolling()
  } catch (e) {
    error.value = e.message || 'Failed to purge the index.'
  } finally {
    purging.value = false
  }
}

onMounted(load)
onUnmounted(() => timer && clearInterval(timer))
</script>

<template>
  <section class="card panel index-card">
    <div class="panel-head">
      <div>
        <h2>Index</h2>
        <p class="intro">
          What docifier has read from your archive folders: each document's text and an embedding
          of it, which suggestions for new scans are compared against. Your documents themselves
          are not part of it.
        </p>
      </div>
    </div>

    <dl v-if="status">
      <dt>Size</dt>
      <dd>
        <strong>{{ size.short }}</strong>
        <span v-if="size.exact" class="muted"> ({{ size.exact }})</span>
      </dd>
      <dt>Documents</dt>
      <dd>{{ status.catalogCount.toLocaleString() }}</dd>
      <dt>Indexing</dt>
      <dd>
        <template v-if="status.running">
          {{ status.paused ? 'Paused' : 'In progress' }} — {{ status.done }} / {{ status.total }}
        </template>
        <template v-else-if="status.stopped">Stopped — it does not resume on its own</template>
        <template v-else>Idle</template>
        · <RouterLink :to="{ name: 'archive' }">Archive page</RouterLink>
      </dd>
    </dl>
    <p v-else-if="!error" class="muted">Loading…</p>

    <div v-if="confirming" class="danger-zone" role="alert">
      <p><strong>Purge the index?</strong></p>
      <ul>
        <li>
          Everything docifier has read from your archive is deleted
          ({{ status?.catalogCount.toLocaleString() }} documents, {{ size.short }}).
        </li>
        <li>
          <strong>A full re-index starts right away</strong> and reads every document in your
          archive again, OCR included. For a large archive this can take hours.
        </li>
        <li>
          Until it has caught up, suggestions for new scans have little or nothing to compare
          against and will be much less accurate.
        </li>
      </ul>
      <p class="muted">Your documents, the review queue and past corrections are not affected.</p>
      <div class="panel-actions">
        <button type="button" class="btn" :disabled="purging" @click="confirming = false">Cancel</button>
        <button type="button" class="btn btn-danger" :disabled="purging" @click="purge">
          {{ purging ? 'Purging…' : 'Purge and re-index everything' }}
        </button>
      </div>
    </div>

    <p v-if="error" class="error-text">{{ error }}</p>
    <p v-if="purged && !confirming" class="success-text">
      Index purged — a full re-index has started. Follow it on the
      <RouterLink :to="{ name: 'archive' }">Archive page</RouterLink>.
    </p>

    <div v-if="!confirming" class="panel-actions">
      <button
        type="button"
        class="btn btn-danger-ghost"
        :disabled="!status || (!status.catalogCount && !status.catalogBytes)"
        @click="confirming = true; purged = false"
      >
        Purge index…
      </button>
    </div>
  </section>
</template>

<style scoped>
.index-card {
  margin-top: 1rem;
  padding: 1.3rem 1.6rem 1.5rem;
  display: flex;
  flex-direction: column;
  gap: 1rem;
}

.panel-head h2 {
  margin: 0 0 0.3rem;
  font-size: 1rem;
}

.intro {
  color: var(--text-muted);
  font-size: 0.88rem;
  margin: 0;
  max-width: 70ch;
}

dl {
  margin: 0;
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: 0.35rem 1.2rem;
  font-size: 0.85rem;
}

dt {
  color: var(--text-muted);
}

dd {
  margin: 0;
  overflow-wrap: anywhere;
}

.muted {
  color: var(--text-muted);
}

.panel-actions {
  display: flex;
  justify-content: flex-end;
  flex-wrap: wrap;
  gap: 0.5rem;
}

.danger-zone {
  padding: 0.9rem 1.1rem;
  border: 1px solid var(--danger-border);
  border-radius: var(--radius-sm);
  background: var(--danger-soft);
  font-size: 0.88rem;
}

.danger-zone p {
  margin: 0 0 0.4rem;
}

.danger-zone ul {
  margin: 0 0 0.6rem;
  padding-left: 1.2rem;
}

.danger-zone li + li {
  margin-top: 0.25rem;
}

.btn-danger {
  background: var(--danger);
  border-color: var(--danger);
  color: var(--accent-contrast);
}

.btn-danger:hover {
  background: var(--danger);
  opacity: 0.9;
}

.error-text {
  color: var(--danger);
  font-size: 0.85rem;
  margin: 0;
}

.success-text {
  color: var(--success);
  font-size: 0.85rem;
  margin: 0;
}

@media (max-width: 640px) {
  .index-card {
    padding: 1.1rem 1rem 1.2rem;
  }
}
</style>
