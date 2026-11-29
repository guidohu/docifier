<script setup>
// The well-lit path for a new user: what to set up, in which order, what is
// done, and what comes next. The archive comes first: indexing it is the
// slow part, and suggestions are built from it.
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import Icon from './Icon.vue'
import { settingsState } from '../settingsStore.js'
import { statusState } from '../statusStore.js'

defineProps({
  // Compact: a card at the top of Settings instead of a page of its own.
  compact: { type: Boolean, default: false },
})

const idx = computed(() => statusState.index)
const hasArchive = computed(() => settingsState.archives.length > 0)
const hasInbox = computed(() => settingsState.uploads.length > 0)
const indexed = computed(() => {
  const s = idx.value
  if (!s || !hasArchive.value) return false
  if (s.running) return false
  return s.scanned ? s.notIndexed === 0 : (s.catalogCount ?? 0) > 0
})
const indexPct = computed(() => {
  const s = idx.value
  return s?.running && s.total ? Math.round((s.done / s.total) * 100) : null
})

const steps = computed(() => [
  {
    key: 'archive',
    title: 'Add your archive',
    text: 'The folder where your documents are already filed, sorted into subfolders. Docifier learns from how it is organized. Have a family and a work archive? Add both.',
    done: hasArchive.value,
    to: { name: 'settings', params: { section: 'archives' } },
    action: 'Add archive',
  },
  {
    key: 'inbox',
    title: 'Choose where new documents arrive',
    text: 'A folder your scanner or phone saves to. Every new PDF in it shows up in your Inbox with a suggestion.',
    done: hasInbox.value,
    to: { name: 'settings', params: { section: 'inbox' } },
    action: 'Add inbox folder',
  },
  {
    key: 'index',
    title: 'Let Docifier read your archives',
    text:
      indexPct.value !== null
        ? `Indexing now — ${indexPct.value}% done. This runs in the background; you can already start.`
        : 'Starts by itself once the archive is chosen and runs in the background. Suggestions get better as it fills in.',
    done: indexed.value,
    progress: indexPct.value,
    to: { name: 'archive' },
    action: 'See progress',
    soft: true,
  },
])

const next = computed(() => steps.value.find((s) => !s.done && !s.soft) ?? null)
const ready = computed(() => hasArchive.value && hasInbox.value)
</script>

<template>
  <section class="setup card" :class="{ compact }">
    <div class="setup-head">
      <Icon :name="ready ? 'check-circle' : 'rocket'" :size="26" class="head-icon" :class="{ ok: ready }" />
      <div>
        <h2 v-if="ready">You're all set</h2>
        <h2 v-else>Set up Docifier in two steps</h2>
        <p v-if="ready">New documents in your inbox folders will appear in your Inbox, ready to file.</p>
        <p v-else>It takes a minute. You can change everything later in Settings.</p>
      </div>
    </div>

    <ol class="steps">
      <li v-for="(s, i) in steps" :key="s.key" class="step" :class="{ done: s.done, current: next?.key === s.key }">
        <span class="marker">
          <Icon v-if="s.done" name="check" :size="14" />
          <template v-else>{{ i + 1 }}</template>
        </span>
        <div class="step-body">
          <strong>{{ s.title }}</strong>
          <p>{{ s.text }}</p>
          <div v-if="s.progress !== null && s.progress !== undefined" class="progress"><div :style="{ width: s.progress + '%' }" /></div>
        </div>
        <RouterLink
          v-if="!s.done && (next?.key === s.key || s.soft)"
          :to="s.to"
          class="btn"
          :class="next?.key === s.key ? 'btn-primary' : 'btn-sm'"
        >{{ s.action }}</RouterLink>
      </li>
    </ol>

    <div v-if="ready && !compact" class="setup-foot">
      <RouterLink to="/" class="btn btn-primary">Go to Inbox</RouterLink>
    </div>
  </section>
</template>

<style scoped>
.setup {
  padding: 1.5rem 1.6rem;
}

.setup.compact {
  margin-bottom: 1.4rem;
}

.setup-head {
  display: flex;
  gap: 0.9rem;
  align-items: flex-start;
  margin-bottom: 1.2rem;
}

.head-icon {
  color: var(--accent);
  margin-top: 0.1rem;
}

.head-icon.ok {
  color: var(--success);
}

.setup-head h2 {
  font-size: 1.2rem;
}

.setup-head p {
  margin: 0.2rem 0 0;
  color: var(--text-muted);
  font-size: 0.9rem;
}

.steps {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
}

.step {
  display: flex;
  align-items: flex-start;
  gap: 0.9rem;
  padding: 0.85rem 0;
  border-top: 1px solid var(--border);
}

.marker {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 1.7rem;
  height: 1.7rem;
  border-radius: 50%;
  border: 1.5px solid var(--border-strong);
  color: var(--text-muted);
  font-size: 0.82rem;
  font-weight: 650;
}

.step.current .marker {
  border-color: var(--accent);
  color: var(--accent);
  background: var(--accent-soft);
}

.step.done .marker {
  border-color: var(--success);
  background: var(--success);
  color: #fff;
}

.step-body {
  flex: 1;
  min-width: 0;
}

.step-body strong {
  font-size: 0.95rem;
}

.step.done .step-body strong {
  color: var(--text-muted);
}

.step-body p {
  margin: 0.15rem 0 0;
  color: var(--text-muted);
  font-size: 0.85rem;
  max-width: 58ch;
}

.step-body .progress {
  margin-top: 0.5rem;
  max-width: 320px;
}

.step .btn {
  flex: none;
  align-self: center;
}

.setup-foot {
  display: flex;
  justify-content: flex-end;
  padding-top: 0.9rem;
  border-top: 1px solid var(--border);
}

@media (max-width: 600px) {
  .step {
    flex-wrap: wrap;
  }
  .step .btn {
    margin-left: 2.6rem;
  }
}
</style>
