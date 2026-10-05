<script setup>
import { onMounted, onUnmounted, ref } from 'vue'
import PendingCard from '../components/PendingCard.vue'
import { fetchPending, rejectPending } from '../api.js'

const pending = ref([])
const errored = ref([])
const loading = ref(true)
const loadError = ref('')
let timer = null

async function load() {
  try {
    const data = await fetchPending()
    pending.value = data.pending ?? []
    errored.value = data.errored ?? []
    loadError.value = ''
  } catch (e) {
    loadError.value = e.message || 'Failed to load the review queue.'
  } finally {
    loading.value = false
  }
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

onMounted(() => {
  load()
  // New scans can land at any time, so poll instead of requiring a manual
  // refresh. Fast enough to feel live, slow enough to be no-cost locally.
  timer = setInterval(load, 8000)
})
onUnmounted(() => clearInterval(timer))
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
      <div v-if="pending.length === 0 && errored.length === 0" class="empty card">
        <p>Nothing waiting for review.</p>
        <p class="hint">Drop a PDF into your upload folder and it'll show up here.</p>
      </div>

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
          <div class="meta mono">{{ item.sourcePath }}</div>
          <div class="err-msg">{{ item.error }}</div>
          <button class="btn btn-sm" @click="dismiss(item.id)">Dismiss</button>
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

.error-item {
  padding: 1rem 1.1rem;
  border-color: var(--danger-border);
  background: var(--danger-soft);
  margin-bottom: 0.8rem;
}

.error-item .meta {
  font-size: 0.8rem;
  color: var(--text-muted);
  margin-bottom: 0.3rem;
}

.err-msg {
  font-size: 0.86rem;
  margin-bottom: 0.7rem;
}
</style>
