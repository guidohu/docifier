<script setup>
// Settings → Filenames: whether the filenames Docifier suggests start with
// the document's date, and in which format. Auto (the default) follows the
// folder the document goes into: dated only if the files already there are.
// Saved on its own; applies to documents processed from then on.
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { fetchNaming, saveNaming } from '../api.js'

const modes = [
  { id: 'auto', label: 'Auto', hint: 'Only when the files in the target folder start with a date too.' },
  { id: 'always', label: 'Always', hint: 'Every filename starts with the date, whatever the folder does.' },
  { id: 'never', label: 'Never', hint: 'No date in filenames.' },
]

const saved = reactive({ dateMode: 'auto', dateFormat: '' })
const form = reactive({ dateMode: 'auto', dateFormat: '' })
const formats = ref([])
const loading = ref(true)
const saving = ref(false)
const error = ref('')
const justSaved = ref(false)

const dirty = computed(() => form.dateMode !== saved.dateMode || form.dateFormat !== saved.dateFormat)
watch(form, () => (justSaved.value = false))

function apply(res) {
  formats.value = res.formats ?? []
  Object.assign(saved, { dateMode: res.dateMode || 'auto', dateFormat: res.dateFormat ?? '' })
  Object.assign(form, saved)
}

onMounted(async () => {
  try {
    apply(await fetchNaming())
  } catch (e) {
    error.value = e.message || 'Could not load the filename settings.'
  } finally {
    loading.value = false
  }
})

async function save() {
  saving.value = true
  error.value = ''
  try {
    apply(await saveNaming({ dateMode: form.dateMode, dateFormat: form.dateFormat }))
    justSaved.value = true
  } catch (e) {
    error.value = e.message || 'Could not save.'
  } finally {
    saving.value = false
  }
}

// --- examples ---

const sample = { YYYY: '2025', YY: '25', MM: '03', DD: '25' }
const spell = (fmt) => fmt.replace(/YYYY|YY|MM|DD/g, (t) => sample[t])

// What a new "Invoice" dated 25 March 2025 would be called next to a dated
// and next to an undated file — mirrors internal/suggest (withPrefs).
const examples = computed(() => {
  const { dateMode: mode, dateFormat: fmt } = form
  const named = (date) => (date ? `${date}_Invoice.pdf` : 'Invoice.pdf')
  const inDated = mode === 'never' ? named('') : named(fmt ? spell(fmt) : '250325')
  let inUndated = named('')
  if (mode === 'always') inUndated = named(spell(fmt || 'YYYY-MM-DD'))
  return [
    { folder: '250101_Receipt.pdf', result: inDated },
    { folder: 'Receipt.pdf', result: inUndated },
  ]
})

const formatHint = computed(() =>
  form.dateMode === 'always'
    ? 'In the folder’s own format, the date is written the way the folder’s files write it — or as YYYY-MM-DD when they have none.'
    : 'In the folder’s own format, the date is written the way the folder’s files write it.',
)
</script>

<template>
  <form class="card panel naming" @submit.prevent="save">
    <div>
      <h2>Filenames</h2>
      <p class="intro">
        Whether the filenames Docifier suggests start with the document’s date, and how it is written. You can still
        pick another date, or none, for each document in the inbox.
      </p>
    </div>

    <p v-if="loading" class="muted">Loading…</p>
    <template v-else>
      <fieldset class="field">
        <legend class="field-label">Date at the start of the filename</legend>
        <div class="modes">
          <label v-for="m in modes" :key="m.id" class="mode" :class="{ active: form.dateMode === m.id }">
            <input v-model="form.dateMode" type="radio" name="date-mode" :value="m.id" />
            <span>
              <strong>{{ m.label }}</strong>
              <span class="mode-hint">{{ m.hint }}</span>
            </span>
          </label>
        </div>
      </fieldset>

      <div class="field">
        <label for="date-format">Date format</label>
        <select id="date-format" v-model="form.dateFormat" :disabled="form.dateMode === 'never'">
          <option value="">As in the folder</option>
          <option v-for="f in formats" :key="f" :value="f">{{ f }} — {{ spell(f) }}</option>
        </select>
        <p class="field-hint">
          <template v-if="form.dateMode === 'never'">Not used: filenames get no date.</template>
          <template v-else-if="!form.dateFormat">{{ formatHint }}</template>
          <template v-else>The date always comes first, followed by the name.</template>
        </p>
      </div>

      <div class="examples" aria-live="polite">
        <span class="field-label">For an invoice dated 25 March 2025</span>
        <dl>
          <template v-for="ex in examples" :key="ex.folder">
            <dt>in a folder with <span class="mono">{{ ex.folder }}</span></dt>
            <dd class="mono">{{ ex.result }}</dd>
          </template>
        </dl>
      </div>

      <p class="field-hint">
        Applies to documents processed from now on. A document already in the inbox keeps its suggestion — use
        “Suggest again” on it to apply the new setting.
      </p>
    </template>

    <p v-if="error" class="error-text">{{ error }}</p>
    <p v-if="justSaved" class="success-text">Saved.</p>

    <div class="actions">
      <button type="submit" class="btn btn-primary" :disabled="loading || saving || !dirty">
        {{ saving ? 'Saving…' : 'Save' }}
      </button>
    </div>
  </form>
</template>

<style scoped>
.naming {
  display: flex;
  flex-direction: column;
  gap: 1.1rem;
}

h2 {
  margin: 0 0 0.3rem;
  font-size: 1rem;
}

.intro {
  color: var(--text-muted);
  font-size: 0.88rem;
  margin: 0;
  max-width: 70ch;
}

fieldset {
  border: 0;
  margin: 0;
  padding: 0;
  min-width: 0;
}

.modes {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(12rem, 1fr));
  gap: 0.5rem;
}

.mode {
  display: flex;
  align-items: flex-start;
  gap: 0.55rem;
  padding: 0.65rem 0.8rem;
  border: 1px solid var(--border);
  border-radius: var(--radius);
  cursor: pointer;
  font-size: 0.88rem;
  transition: border-color 0.12s ease, background 0.12s ease;
}

.mode:hover {
  border-color: var(--border-strong);
}

.mode.active {
  border-color: var(--accent);
  background: var(--accent-soft);
}

.mode input {
  margin-top: 0.2rem;
  accent-color: var(--accent);
}

.mode-hint {
  display: block;
  margin-top: 0.15rem;
  color: var(--text-muted);
  font-size: 0.8rem;
}

.examples dl {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: 0.3rem 1rem;
  margin: 0;
  padding: 0.7rem 0.9rem;
  border-radius: var(--radius);
  background: var(--surface-muted);
  font-size: 0.85rem;
}

.examples dt {
  color: var(--text-muted);
}

.examples dd {
  margin: 0;
  overflow-wrap: anywhere;
}

@media (max-width: 560px) {
  .examples dl {
    grid-template-columns: 1fr;
  }
  .examples dd {
    margin-bottom: 0.4rem;
  }
}

.actions {
  display: flex;
  justify-content: flex-end;
}
</style>
