<script setup>
import { computed, onUnmounted, reactive, ref, watch } from 'vue'
import ConfidenceBadge from './ConfidenceBadge.vue'
import ArchivePath from './ArchivePath.vue'
import ArchiveFolderPicker from './ArchiveFolderPicker.vue'
import { archiveNames, hasSeveralArchives, joinArchivePath, splitArchivePath } from '../archivePath.js'
import { extensionOf, fromTemplate } from '../filenameDate.js'
import { thumbnailUrl, pendingFileUrl, acceptPending, rejectPending, retryPending, browseArchive } from '../api.js'

const props = defineProps({
  item: { type: Object, required: true },
  selected: { type: Boolean, default: false },
})

// Emitted once the API call actually succeeds, so the parent list only
// drops the card when the server has confirmed the move/rejection.
const emit = defineEmits(['resolved', 'reprocess', 'select'])

// The destination folder: with several archive folders, which one (picked
// from a list) and the folder inside it; with one, just the folder.
const several = computed(() => hasSeveralArchives())
const archives = computed(() => archiveNames())
const destArchive = ref('')
const destSub = ref('')
const dir = computed({
  get: () => (several.value ? joinArchivePath(destArchive.value, destSub.value) : destSub.value),
  set: (v) => {
    const { archive, rest } = splitArchivePath(v)
    destArchive.value = archive
    destSub.value = rest
  },
})
dir.value = props.item.suggestedDir ?? ''
// Docifier's own suggestion, as the fields first showed it, for Reset.
const suggestedDir = dir.value
const suggestedFilename = props.item.suggestedFilename ?? ''
const browsing = ref(false)
const filename = ref(suggestedFilename)
const dirChanged = computed(() => dir.value !== suggestedDir)
const filenameChanged = computed(() => filename.value !== suggestedFilename)
const busy = ref(false)
const error = ref('')
const imgFailed = ref(false)

// What the destination folder already holds, so the suggestion can be checked
// against it: same naming style? already there? Listed for the selected card
// only (one request per card on a long queue would be wasteful, and in ownCloud
// each is a round trip), and kept in step with the Folder field.
const folder = reactive({ loading: false, exists: true, files: [], error: '' })
const maxFilesShown = 40
let folderRequest = 0
let folderTimer = null

function folderPath() {
  const d = dir.value.trim().replace(/^\/+|\/+$/g, '')
  return d === '.' ? '' : d
}

// Several archives, none picked yet: there is no folder to list.
const noArchive = computed(() => several.value && !destArchive.value)

async function loadFolder() {
  const mine = ++folderRequest
  if (noArchive.value) {
    folder.files = []
    folder.exists = true
    folder.error = ''
    folder.loading = false
    return
  }
  folder.loading = true
  try {
    const res = await browseArchive(folderPath(), { stats: false })
    if (mine !== folderRequest) return // the field changed meanwhile
    const entries = res.entries ?? []
    folder.files = entries.filter((e) => !e.isDir)
    folder.exists = true
    folder.error = ''
  } catch (e) {
    if (mine !== folderRequest) return
    folder.files = []
    // The server answers "not a directory" for a folder that isn't there yet:
    // that is normal for a suggestion that creates a new one.
    const missing = /not a directory/i.test(e.message || '')
    folder.exists = !missing
    folder.error = missing ? '' : e.message || 'Could not list the folder.'
  } finally {
    if (mine === folderRequest) folder.loading = false
  }
}

watch(
  [dir, () => props.selected],
  () => {
    clearTimeout(folderTimer)
    if (!props.selected) return
    folderTimer = setTimeout(loadFolder, 300)
  },
  { immediate: true },
)
onUnmounted(() => clearTimeout(folderTimer))

// Date-prefixed names read best newest first; anything else alphabetically.
const sortedFiles = computed(() => {
  const names = [...folder.files].sort((a, b) => a.name.localeCompare(b.name))
  const dated = names.filter((f) => /^\d/.test(f.name)).length
  return dated * 2 >= names.length ? names.reverse() : names
})
const shownFiles = computed(() => sortedFiles.value.slice(0, maxFilesShown))
const hiddenFiles = computed(() => Math.max(0, sortedFiles.value.length - maxFilesShown))
const clashes = (name) => name === filename.value.trim()

const candidates = props.item.candidates ?? []
const dateOptions = props.item.dateOptions ?? []

// A file already in the folder can serve as the template for the filename:
// its name is kept and only its date is swapped for the one picked here.
const template = ref('')
const extension = extensionOf(suggestedFilename) || extensionOf(props.item.sourcePath ?? '') || '.pdf'
const templated = (date) => fromTemplate(template.value, date, extension)

// Which date option is in effect is derived from the filename itself, so the
// highlight follows the field: picking a chip sets the filename, and editing
// the filename by hand away from every option clears the highlight. A
// filename made from the template counts for the date it was made with.
const activeDateOption = computed(() => {
  const name = filename.value.trim()
  return dateOptions.find((o) => o.filename === name || (template.value && templated(o.date) === name))
})

// The date a template gets: the chip in effect, else the one last picked
// (the filename may have been edited since), else docifier's choice.
const suggestedDate = dateOptions.find((o) => o.filename === suggestedFilename)?.date ?? props.item.docDate ?? ''
const pickedDate = ref(suggestedDate)
const currentDate = computed(() => (activeDateOption.value ? activeDateOption.value.date : pickedDate.value))
// Whether the filename is still exactly what the template gave.
const usingTemplate = computed(() => !!template.value && filename.value.trim() === templated(currentDate.value))

function pickDate(option) {
  const keepTemplate = usingTemplate.value
  pickedDate.value = option.date
  filename.value = keepTemplate ? templated(option.date) : option.filename
}

function useTemplate(name) {
  const date = currentDate.value
  template.value = name
  filename.value = templated(date)
}

function resetFilename() {
  template.value = ''
  pickedDate.value = suggestedDate
  filename.value = suggestedFilename
}

function resetDir() {
  dir.value = suggestedDir
}

function percent(p) {
  return Math.round(p * 100) + '%'
}
const neighbors = props.item.neighbors ?? []
// Filenames the top candidate folder already holds — the naming convention
// the suggested filename is meant to follow.
const exampleFilenames = (candidates[0]?.exampleFilenames ?? []).slice(0, 3)
// Every prompt sent to a language model for this suggestion; the list shows
// what they were for, the full text opens in a modal.
const prompts = props.item.prompts ?? []
const hasDetails = neighbors.length > 0 || candidates.length > 0 || prompts.length > 0
const openPrompt = ref(null)

function onPromptKeydown(e) {
  if (e.key === 'Escape') openPrompt.value = null
}

watch(openPrompt, (p) => {
  if (p) window.addEventListener('keydown', onPromptKeydown)
  else window.removeEventListener('keydown', onPromptKeydown)
})
onUnmounted(() => window.removeEventListener('keydown', onPromptKeydown))

const copied = ref(false)
async function copyPrompt() {
  try {
    await navigator.clipboard.writeText(openPrompt.value.text)
    copied.value = true
    setTimeout(() => (copied.value = false), 1500)
  } catch {
    // Clipboard access can be denied (e.g. plain http); the text is selectable.
  }
}

function pct(score) {
  return `${Math.round((score ?? 0) * 100)}%`
}

function pickCandidate(candidateDir) {
  dir.value = candidateDir
}

function chooseFolder(p) {
  dir.value = p
  browsing.value = false
}

async function accept() {
  if (noArchive.value) {
    error.value = 'Choose the archive to file it into.'
    return
  }
  if (!filename.value.trim()) {
    error.value = 'Filename cannot be empty.'
    return
  }
  error.value = ''
  busy.value = true
  try {
    await acceptPending(props.item.id, dir.value.trim(), filename.value.trim())
    emit('resolved', props.item.id)
  } catch (e) {
    error.value = e.message || 'Failed to accept.'
  } finally {
    busy.value = false
  }
}

// Re-runs the whole pipeline on the source file. The server flips the item
// to "processing" before responding, so the parent's refresh moves this card
// into the Processing list, and a fresh suggestion replaces it when done —
// any edits made to the fields here are discarded.
async function reprocess() {
  error.value = ''
  busy.value = true
  try {
    await retryPending(props.item.id)
    emit('reprocess', props.item.id)
  } catch (e) {
    error.value = e.message || 'Failed to reprocess.'
    busy.value = false
  }
}

async function reject() {
  error.value = ''
  busy.value = true
  try {
    await rejectPending(props.item.id)
    emit('resolved', props.item.id)
  } catch (e) {
    error.value = e.message || 'Failed to reject.'
    busy.value = false
  }
}
</script>

<template>
  <article
    class="card item"
    :class="{ selected }"
    @click="emit('select', item.id)"
    @focusin="emit('select', item.id)"
  >
    <div class="preview">
      <img
        v-if="!imgFailed"
        :src="thumbnailUrl(item.id)"
        alt="Page preview"
        @error="imgFailed = true"
      />
      <div v-else class="preview-fallback">No preview</div>
      <a
        class="open-pdf"
        :href="pendingFileUrl(item.id)"
        target="_blank"
        rel="noopener"
        @click.stop
      >Open PDF</a>
    </div>

    <div class="fields">
      <div class="meta">
        <span v-if="item.docType" class="doc-type">{{ item.docType }}</span>
        <span v-if="item.docDate" class="doc-date">{{ item.docDate }}</span>
        <ConfidenceBadge :confidence="item.confidence" />
      </div>

      <p v-if="item.rationale" class="rationale">{{ item.rationale }}</p>

      <div v-if="dateOptions.length > 1" class="candidates">
        <span class="candidates-label">Which date goes into the filename?</span>
        <div class="candidate-chips">
          <button
            v-for="o in dateOptions"
            :key="o.date || 'none'"
            type="button"
            class="candidate-chip"
            :class="{ selected: activeDateOption === o }"
            :disabled="busy"
            @click="pickDate(o)"
          >
            <span class="mono">{{ o.date || 'No date' }}</span>
            <span v-if="o.date && o.label" class="candidate-count">{{ o.label }}</span>
            <span v-if="o.date && o.probability > 0" class="candidate-count">{{ percent(o.probability) }}</span>
          </button>
        </div>
      </div>

      <div v-if="candidates.length > 1" class="candidates">
        <span class="candidates-label">Most likely folders, based on similar documents already filed:</span>
        <div class="candidate-chips">
          <button
            v-for="c in candidates"
            :key="c.dir"
            type="button"
            class="candidate-chip"
            :class="{ selected: dir === c.dir }"
            :title="c.exampleFilenames && c.exampleFilenames.length ? c.exampleFilenames.join('\n') : ''"
            :disabled="busy"
            @click="pickCandidate(c.dir)"
          >
            <ArchivePath :path="c.dir" />
            <span class="candidate-count">{{ c.count }} similar</span>
          </button>
        </div>
      </div>

      <details v-if="item.summary" class="details" @click.stop>
        <summary>Summary</summary>
        <p class="summary-text">{{ item.summary }}</p>
      </details>

      <details v-if="hasDetails" class="details" @click.stop>
        <summary>Why this suggestion?</summary>

        <section v-if="neighbors.length">
          <h4>Similar documents in the archive</h4>
          <ul>
            <li v-for="n in neighbors" :key="n.path">
              <span class="score">{{ pct(n.score) }}</span>
              <ArchivePath class="path" :path="n.path" />
            </li>
          </ul>
        </section>

        <section v-if="candidates.length">
          <h4>Candidate folders</h4>
          <ul>
            <li v-for="c in candidates" :key="c.dir">
              <span class="score">{{ pct(c.score) }}</span>
              <ArchivePath class="path" :path="c.dir" />
              <span class="candidate-count">{{ c.count }} similar</span>
            </li>
          </ul>
        </section>

        <section v-if="exampleFilenames.length">
          <h4>Example filenames in the top folder</h4>
          <ul>
            <li v-for="f in exampleFilenames" :key="f">
              <span class="path">{{ f }}</span>
            </li>
          </ul>
        </section>

        <section v-if="prompts.length">
          <h4>Prompts</h4>
          <ul>
            <li v-for="p in prompts" :key="p.name">
              <button type="button" class="prompt-link" @click="openPrompt = p; copied = false">{{ p.name }}</button>
              <span v-if="p.model" class="candidate-count">{{ p.model }}</span>
            </li>
          </ul>
        </section>
      </details>

      <div class="field">
        <div class="field-head">
          <label :for="`dir-${item.id}`">{{ several ? 'Archive and folder' : 'Folder (relative to archive root)' }}</label>
          <button
            v-if="dirChanged"
            type="button"
            class="reset-link"
            :disabled="busy"
            title="Back to the folder docifier suggested"
            @click.stop="resetDir"
          >Reset</button>
        </div>
        <div class="dest">
          <select
            v-if="several"
            v-model="destArchive"
            class="dest-archive"
            aria-label="Archive"
            :class="{ invalid: error && noArchive }"
            :disabled="busy"
          >
            <option value="" disabled>Archive…</option>
            <option v-for="a in archives" :key="a" :value="a">{{ a }}</option>
          </select>
          <input
            :id="`dir-${item.id}`"
            v-model="destSub"
            type="text"
            :placeholder="several ? 'top level of the archive' : 'archive root'"
            :disabled="busy"
          />
          <button type="button" class="btn btn-sm" :disabled="busy" @click.stop="browsing = true">Browse…</button>
        </div>
      </div>
      <div class="field">
        <div class="field-head">
          <label :for="`file-${item.id}`">Filename</label>
          <button
            v-if="filenameChanged"
            type="button"
            class="reset-link"
            :disabled="busy"
            title="Back to the filename docifier suggested"
            @click.stop="resetFilename"
          >Reset</button>
        </div>
        <input
          :id="`file-${item.id}`"
          v-model="filename"
          type="text"
          :class="{ invalid: error && !filename.trim() }"
          :disabled="busy"
        />
        <p v-if="usingTemplate" class="field-note">
          Follows <span class="mono">{{ template }}</span>; picking another date keeps it.
        </p>
      </div>

      <div class="folder-files">
        <div class="folder-files-head">
          <strong>Already in this folder</strong>
          <span v-if="selected && folder.exists && !folder.loading" class="count">{{ folder.files.length }} file{{ folder.files.length === 1 ? '' : 's' }}</span>
          <span v-if="folder.loading" class="count">loading…</span>
        </div>

        <p v-if="!selected" class="note">Click this card to list the files in the folder.</p>
        <p v-else-if="noArchive" class="note">Choose an archive to see what is in the folder.</p>
        <template v-else>
          <p v-if="folder.error" class="error-text">{{ folder.error }}</p>
          <p v-else-if="!folder.exists" class="note">This folder doesn't exist yet — it will be created when you accept.</p>
          <template v-else>
            <ul v-if="shownFiles.length" class="file-list">
              <li
                v-for="f in shownFiles"
                :key="f.path"
                :class="{ clash: clashes(f.name), template: usingTemplate && template === f.name }"
              >
                <span class="file-name">
                  <span class="mono">{{ f.name }}</span>
                  <span v-if="clashes(f.name)" class="clash-note">same name — accepting will be refused</span>
                </span>
                <button
                  type="button"
                  class="template-btn"
                  :disabled="busy"
                  :title="`Name this document like ${f.name}, with the date picked above`"
                  @click.stop="useTemplate(f.name)"
                >Use as template</button>
              </li>
            </ul>
            <p v-else-if="!folder.loading" class="note">No files in this folder yet.</p>
            <p v-if="hiddenFiles" class="note">… and {{ hiddenFiles }} more</p>
          </template>
        </template>
      </div>

      <p v-if="error" class="error-text">{{ error }}</p>

      <div class="actions">
        <button class="btn btn-primary" :disabled="busy" @click="accept">
          {{ busy ? 'Working…' : 'Accept' }}
        </button>
        <button
          class="btn"
          :disabled="busy"
          title="Run the document through the pipeline again for a fresh suggestion"
          @click="reprocess"
        >Reprocess</button>
        <button class="btn btn-danger-ghost" :disabled="busy" @click="reject">Reject</button>
      </div>
    </div>

    <ArchiveFolderPicker v-if="browsing" :start="dir" @select="chooseFolder" @close="browsing = false" />

    <Teleport to="body">
      <div v-if="openPrompt" class="overlay" @click.self="openPrompt = null">
        <div class="prompt-modal card" role="dialog" aria-modal="true" :aria-label="openPrompt.name">
          <div class="prompt-header">
            <div>
              <strong>{{ openPrompt.name }}</strong>
              <span v-if="openPrompt.model" class="candidate-count"> · sent to {{ openPrompt.model }}</span>
            </div>
            <div class="prompt-actions">
              <button type="button" class="btn btn-sm" @click="copyPrompt">{{ copied ? 'Copied' : 'Copy' }}</button>
              <button type="button" class="btn btn-sm" @click="openPrompt = null">Close</button>
            </div>
          </div>
          <pre class="prompt-text">{{ openPrompt.text }}</pre>
        </div>
      </div>
    </Teleport>
  </article>
</template>

<style scoped>
.item {
  display: flex;
  gap: 1.1rem;
  padding: 1.1rem;
  margin-bottom: 1rem;
}

.item {
  cursor: pointer;
  transition: border-color 0.12s ease, box-shadow 0.12s ease;
}

.item.selected {
  border-color: var(--accent);
  box-shadow: 0 0 0 1px var(--accent), var(--shadow-sm);
}

.preview {
  position: relative;
  flex: none;
  width: 130px;
  height: 168px;
  border-radius: var(--radius-sm);
  overflow: hidden;
  background: var(--surface-muted);
  border: 1px solid var(--border);
}

/* The embedded viewer is hidden on narrow screens (see ReviewQueue), so
   this link is the way to read the full document there. */
.open-pdf {
  position: absolute;
  inset: auto 0 0 0;
  padding: 0.3rem 0;
  text-align: center;
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--accent);
  text-decoration: none;
  background: color-mix(in srgb, var(--surface) 90%, transparent);
  border-top: 1px solid var(--border);
}

.open-pdf:hover {
  text-decoration: underline;
}

.preview img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}

.preview-fallback {
  width: 100%;
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-faint);
  font-size: 0.75rem;
  text-align: center;
  padding: 0.5rem;
}

.fields {
  flex: 1;
  min-width: 0;
}

.meta {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  margin-bottom: 0.5rem;
  flex-wrap: wrap;
}

.doc-type {
  font-weight: 650;
  text-transform: capitalize;
  font-size: 0.85rem;
}

.doc-date {
  color: var(--text-muted);
  font-size: 0.82rem;
}

.summary-text {
  margin: 0.4rem 0 0;
  font-size: 0.86rem;
  color: var(--text);
}

.dest {
  display: flex;
  gap: 0.4rem;
  align-items: stretch;
}

.dest input {
  flex: 1;
  min-width: 0;
}

.dest-archive {
  flex: 0 1 auto;
  max-width: 35%;
  min-width: 5.5rem;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface);
  color: var(--text);
  font-size: 0.85rem;
  padding: 0 0.4rem;
}

.dest-archive.invalid {
  border-color: var(--danger);
}

.dest .btn {
  flex: none;
}

.rationale {
  margin: 0 0 0.7rem;
  font-size: 0.82rem;
  font-style: italic;
  color: var(--text-muted);
}

.field + .field {
  margin-top: 0.55rem;
}

.field-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 0.5rem;
}

.reset-link {
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  font-size: 0.75rem;
  color: var(--accent);
  cursor: pointer;
}

.reset-link:hover {
  text-decoration: underline;
  text-underline-offset: 2px;
}

.field-note {
  margin: 0.3rem 0 0;
  font-size: 0.75rem;
  color: var(--text-faint);
  overflow-wrap: anywhere;
}

.candidates {
  margin-bottom: 0.7rem;
}

.candidates + .candidates {
  margin-top: 0.2rem;
}

.candidates-label {
  display: block;
  font-size: 0.78rem;
  color: var(--text-muted);
  margin-bottom: 0.35rem;
}

.candidate-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 0.4rem;
}

.candidate-chip {
  display: inline-flex;
  align-items: baseline;
  gap: 0.4rem;
  border: 1px solid var(--border);
  background: var(--surface);
  border-radius: var(--radius-sm);
  padding: 0.3rem 0.6rem;
  font-size: 0.82rem;
  color: var(--text);
  cursor: pointer;
}

.candidate-chip:hover {
  border-color: var(--accent);
}

.candidate-chip.selected {
  border-color: var(--accent);
  background: var(--accent-soft, var(--surface-muted));
}

.candidate-count {
  font-size: 0.72rem;
  color: var(--text-faint);
}

.details {
  margin-bottom: 0.7rem;
  font-size: 0.8rem;
  color: var(--text-muted);
}

.details summary {
  cursor: pointer;
  font-weight: 600;
  user-select: none;
}

.details h4 {
  margin: 0.6rem 0 0.2rem;
  font-size: 0.75rem;
  font-weight: 650;
  text-transform: uppercase;
  letter-spacing: 0.03em;
  color: var(--text-faint);
}

.details ul {
  margin: 0;
  padding: 0;
  list-style: none;
}

.details li {
  display: flex;
  align-items: baseline;
  gap: 0.5rem;
  padding: 0.1rem 0;
}

.details .score {
  flex: none;
  width: 2.6rem;
  text-align: right;
  font-variant-numeric: tabular-nums;
}

.details .path {
  min-width: 0;
  overflow-wrap: anywhere;
  color: var(--text);
}

.folder-files {
  margin-top: 0.7rem;
  font-size: 0.8rem;
}

.folder-files-head {
  display: flex;
  align-items: baseline;
  gap: 0.5rem;
  margin-bottom: 0.3rem;
}

.folder-files-head strong {
  font-size: 0.75rem;
  font-weight: 650;
  text-transform: uppercase;
  letter-spacing: 0.03em;
  color: var(--text-faint);
}

.folder-files .count,
.folder-files .note {
  color: var(--text-faint);
  margin: 0;
}

.folder-files .error-text {
  margin: 0;
}

.file-list {
  list-style: none;
  margin: 0;
  padding: 0.3rem 0.5rem;
  max-height: 11rem;
  overflow-y: auto;
  background: var(--surface-muted);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
}

.file-list li {
  display: flex;
  align-items: baseline;
  gap: 0.5rem;
  padding: 0.1rem 0;
}

.file-name {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}

.file-list li.template .file-name {
  color: var(--accent);
  font-weight: 600;
}

/* Quiet until the row is pointed at or focused, so a long list stays
   readable; always shown where there is no hover (touch). */
.template-btn {
  flex: none;
  padding: 0.05rem 0.4rem;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface);
  color: var(--text-muted);
  font-size: 0.72rem;
  font-weight: 560;
  cursor: pointer;
  opacity: 0;
  transition: opacity 0.1s ease;
}

.file-list li:hover .template-btn,
.template-btn:focus-visible {
  opacity: 1;
}

.template-btn:hover {
  border-color: var(--accent);
  color: var(--accent);
}

@media (hover: none) {
  .template-btn {
    opacity: 1;
  }
}

.file-list li.clash {
  color: var(--danger);
  font-weight: 600;
}

.clash-note {
  margin-left: 0.5rem;
  font-weight: 400;
  font-size: 0.74rem;
}

.prompt-link {
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  color: var(--accent);
  cursor: pointer;
  text-decoration: underline;
  text-underline-offset: 2px;
}

.overlay {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.45);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 100;
  padding: 1.5rem;
}

.prompt-modal {
  width: min(900px, 100%);
  max-height: min(85vh, 100%);
  display: flex;
  flex-direction: column;
  padding: 0.9rem;
  cursor: auto;
}

.prompt-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.8rem;
  margin-bottom: 0.7rem;
}

.prompt-actions {
  display: flex;
  gap: 0.4rem;
  flex: none;
}

.prompt-text {
  flex: 1;
  margin: 0;
  overflow: auto;
  padding: 0.8rem 0.9rem;
  background: var(--surface-muted);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 0.8rem;
  line-height: 1.5;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  color: var(--text);
}

.error-text {
  color: var(--danger);
  font-size: 0.8rem;
  margin: 0.5rem 0 0;
}

.actions {
  margin-top: 0.85rem;
  display: flex;
  gap: 0.5rem;
}

@media (max-width: 560px) {
  .item {
    flex-direction: column;
  }
  .preview {
    width: 100%;
    height: 140px;
  }
}
</style>
