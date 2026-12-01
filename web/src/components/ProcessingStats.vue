<script setup>
// Settings → Statistics: how often suggestions were kept (see
// SuggestionQuality.vue), then where processing time goes, step by step, for
// indexing the archive and for new documents in the review queue. Each file
// counts with its latest run; files processed before docifier recorded
// timings are not in it. Refreshes itself while it is shown.
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { clearStats, fetchStats } from '../api.js'
import { formatDuration } from '../processingSteps.js'
import { formatDateTime } from '../time.js'
import StepDonut from './StepDonut.vue'
import SuggestionQuality from './SuggestionQuality.vue'

const stats = ref(null)
const error = ref('')
const confirmClear = ref(false)
const clearing = ref(false)

async function load() {
  try {
    stats.value = await fetchStats()
    error.value = ''
  } catch (e) {
    error.value = e.message || 'Could not load the statistics.'
  }
}

let timer = null
onMounted(() => {
  load()
  timer = setInterval(load, 15000)
})
onBeforeUnmount(() => clearInterval(timer))

async function clear() {
  clearing.value = true
  try {
    await clearStats()
    confirmClear.value = false
    await load()
  } catch (e) {
    error.value = e.message || 'Could not clear the statistics.'
  } finally {
    clearing.value = false
  }
}

function stepsTotal(t) {
  return t.steps.reduce((sum, s) => sum + s.ms, 0)
}

function summary(t) {
  const parts = [`${t.files.toLocaleString()} file${t.files === 1 ? '' : 's'}`]
  const total = stepsTotal(t)
  parts.push(`${formatDuration(total)} in all`)
  if (t.files) parts.push(`${formatDuration(total / t.files)} per file`)
  if (t.pages) {
    parts.push(`${t.pages.toLocaleString()} page${t.pages === 1 ? '' : 's'} read, ${t.ocrPages.toLocaleString()} by OCR`)
  }
  return parts.join(' · ')
}

const sections = computed(() => {
  if (!stats.value) return []
  return [
    {
      key: 'index',
      title: 'Archive indexing',
      intro: 'Reading the files already in your archive so suggestions can be based on them.',
      empty: 'Nothing timed yet. Timings are recorded from now on, whenever a file of the archive is indexed.',
      totals: stats.value.index,
    },
    {
      key: 'review',
      title: 'Review queue',
      intro: 'New documents from your inbox folders, until their suggestion is ready to review — including the language model calls.',
      empty: 'Nothing timed yet. Timings are recorded from now on, whenever a new document is processed.',
      totals: stats.value.review,
    },
  ]
})

const anything = computed(() => sections.value.some((s) => s.totals.files > 0))
</script>

<template>
  <div class="stats">
    <p v-if="error" class="stats-error">{{ error }}</p>
    <div v-if="!stats && !error" class="card skeleton" />

    <SuggestionQuality v-if="stats?.quality" :quality="stats.quality" />

    <section v-for="s in sections" :key="s.key" class="card panel">
      <div>
        <h2>{{ s.title }}</h2>
        <p class="intro">{{ s.intro }}</p>
      </div>
      <template v-if="s.totals.files">
        <p class="summary">
          {{ summary(s.totals) }}
          <span v-if="s.totals.since" class="since">· since {{ formatDateTime(s.totals.since) }}</span>
        </p>
        <StepDonut
          :steps="s.totals.steps"
          :files="s.totals.files"
          :label="`${s.title}: time spent in each step, listed in the table`"
        />
      </template>
      <p v-else class="empty">{{ s.empty }}</p>
    </section>

    <div v-if="anything" class="clear-row">
      <p class="note">Timings: each file counts once, with its latest run.</p>
      <template v-if="!confirmClear">
        <button type="button" class="btn btn-sm" @click="confirmClear = true">Clear timings</button>
      </template>
      <template v-else>
        <span class="confirm">Forget all timings and start counting again? Suggestion quality stays.</span>
        <button type="button" class="btn btn-sm btn-primary" :disabled="clearing" @click="clear">Clear</button>
        <button type="button" class="btn btn-sm" @click="confirmClear = false">Cancel</button>
      </template>
    </div>
  </div>
</template>

<style scoped>
.stats {
  display: flex;
  flex-direction: column;
  gap: 1rem;
}

.panel {
  padding: 1.3rem 1.6rem 1.5rem;
  display: flex;
  flex-direction: column;
  gap: 1rem;
}

h2 {
  margin: 0 0 0.3rem;
  font-size: 1rem;
}

.intro {
  margin: 0;
  color: var(--text-muted);
  font-size: 0.88rem;
  max-width: 65ch;
}

.summary {
  margin: 0;
  font-size: 0.88rem;
}

.since {
  color: var(--text-muted);
}

.empty {
  margin: 0;
  color: var(--text-faint);
  font-size: 0.88rem;
}

.clear-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.5rem;
  font-size: 0.85rem;
}

.note {
  margin: 0 auto 0 0;
  color: var(--text-muted);
}

.confirm {
  color: var(--text);
}

.stats-error {
  color: var(--danger);
  background: var(--danger-soft);
  border: 1px solid var(--danger-border);
  border-radius: var(--radius-sm);
  padding: 0.6rem 0.9rem;
  font-size: 0.88rem;
  margin: 0;
}

.skeleton {
  height: 260px;
}

@media (max-width: 560px) {
  .panel {
    padding: 1.1rem 1rem 1.2rem;
  }
}
</style>
