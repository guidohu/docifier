<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import FolderPicker from '../components/FolderPicker.vue'
import { fetchOllamaModels, saveSettings } from '../api.js'
import { settingsState, refreshSettings } from '../settingsStore.js'

const form = reactive({
  uploadDir: '',
  archiveDir: '',
  ollamaHost: '',
  ocrHost: '',
  visionModel: '',
  embedModel: '',
})

const models = ref([])
const modelsError = ref('')
const saving = ref(false)
const saveError = ref('')
const saved = ref(false)

const isWizard = computed(() => !settingsState.configured)

function loadForm() {
  form.uploadDir = settingsState.uploadDir
  form.archiveDir = settingsState.archiveDir
  form.ollamaHost = settingsState.ollamaHost
  form.ocrHost = settingsState.ocrHost
  form.visionModel = settingsState.visionModel
  form.embedModel = settingsState.embedModel
}

async function loadModels() {
  try {
    const res = await fetchOllamaModels()
    models.value = res.models ?? []
    modelsError.value = ''
  } catch (e) {
    // Not fatal — the fields stay free-text, just without a picklist.
    modelsError.value = "Couldn't reach Ollama to list installed models; you can still type a model name directly."
  }
}

async function save() {
  saving.value = true
  saveError.value = ''
  saved.value = false
  try {
    const result = await saveSettings({ ...form })
    Object.assign(settingsState, result, { loaded: true, error: '' })
    saved.value = true
    loadModels() // host may have changed; refresh the picklist
  } catch (e) {
    saveError.value = e.message || 'Failed to save settings.'
  } finally {
    saving.value = false
  }
}

onMounted(async () => {
  if (!settingsState.loaded) await refreshSettings()
  loadForm()
  loadModels()
})
</script>

<template>
  <div>
    <div v-if="isWizard" class="welcome card">
      <h1>Welcome to Docifier</h1>
      <p>
        Before it can watch for scans and suggest where to file them, it needs to know two
        folders and which local Ollama models to use. You can change all of this again later
        from Settings.
      </p>
    </div>
    <h1 v-else>Settings</h1>

    <form class="card form" @submit.prevent="save">
      <div class="field">
        <label for="upload-dir">Upload folder</label>
        <p class="hint">Where your scanner writes new PDFs.</p>
        <div class="row">
          <input id="upload-dir" v-model="form.uploadDir" type="text" placeholder="/path/to/scanner/upload" />
          <FolderPicker v-model="form.uploadDir" />
        </div>
      </div>

      <div class="field">
        <label for="archive-dir">Archive folder</label>
        <p class="hint">The root of your existing, already-organized document archive.</p>
        <div class="row">
          <input id="archive-dir" v-model="form.archiveDir" type="text" placeholder="/path/to/existing/archive" />
          <FolderPicker v-model="form.archiveDir" />
        </div>
      </div>

      <div class="field">
        <label for="ollama-host">Ollama server</label>
        <input id="ollama-host" v-model="form.ollamaHost" type="text" placeholder="http://localhost:11434" />
      </div>

      <div class="field">
        <label for="ocr-host">OCR service</label>
        <p class="hint">The docifier-ocr sidecar that reads text off each scanned page.</p>
        <input id="ocr-host" v-model="form.ocrHost" type="text" placeholder="http://localhost:8000" />
      </div>

      <div class="field">
        <label for="vision-model">Suggestion model</label>
        <p class="hint">Proposes a filename for each new document, grounded in similar documents already filed. OCR is handled separately, so no vision capability is needed here — a small instruct model works well and keeps memory use low.</p>
        <input id="vision-model" v-model="form.visionModel" type="text" list="vision-models" placeholder="qwen2.5:1.5b" />
        <datalist id="vision-models">
          <option v-for="m in models" :key="m" :value="m" />
        </datalist>
      </div>

      <div class="field">
        <label for="embed-model">Embedding model</label>
        <p class="hint">Used to find similar documents already in your archive.</p>
        <input id="embed-model" v-model="form.embedModel" type="text" list="embed-models" placeholder="embeddinggemma" />
        <datalist id="embed-models">
          <option v-for="m in models" :key="m" :value="m" />
        </datalist>
      </div>

      <p v-if="modelsError" class="note">{{ modelsError }}</p>
      <p v-if="saveError" class="error-text">{{ saveError }}</p>
      <p v-if="saved" class="success-text">Saved — changes are applied immediately, no restart needed.</p>

      <div class="actions">
        <button type="submit" class="btn btn-primary" :disabled="saving">
          {{ saving ? 'Saving…' : 'Save' }}
        </button>
      </div>
    </form>
  </div>
</template>

<style scoped>
.welcome {
  padding: 1.6rem 1.8rem;
  margin-bottom: 1.5rem;
}

.welcome h1 {
  margin-bottom: 0.5rem;
}

.welcome p {
  color: var(--text-muted);
  margin: 0;
  max-width: 65ch;
}

h1 {
  margin-bottom: 1.2rem;
}

.form {
  padding: 1.4rem 1.6rem;
  display: flex;
  flex-direction: column;
  gap: 1.3rem;
}

.field label {
  font-size: 0.9rem;
  font-weight: 650;
  color: var(--text);
  margin-bottom: 0.15rem;
}

.hint {
  color: var(--text-muted);
  font-size: 0.82rem;
  margin: 0 0 0.5rem;
}

.row {
  display: flex;
  gap: 0.5rem;
  align-items: stretch;
}

.row input {
  flex: 1;
}

input[type='text'] {
  width: 100%;
  padding: 0.5rem 0.65rem;
  border-radius: var(--radius-sm);
  border: 1px solid var(--border);
  background: var(--surface);
  color: var(--text);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 0.85rem;
}

input[type='text']:focus {
  outline: none;
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft);
}

.note {
  color: var(--text-faint);
  font-size: 0.82rem;
  margin: 0;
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

.actions {
  margin-top: 0.2rem;
}
</style>
