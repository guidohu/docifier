<script setup>
// Where one document goes: the three decisions (folder, date, filename), each
// pre-filled with docifier's suggestion and with its reasoning one click
// away ("Why?"), a preview of the resulting path, and Accept. Shown for the
// document selected in the inbox.
import { computed, onUnmounted, reactive, ref, watch } from 'vue'
import ArchivePath from './ArchivePath.vue'
import ArchiveFolderPicker from './ArchiveFolderPicker.vue'
import Icon from './Icon.vue'
import { archiveNames, hasSeveralArchives, joinArchivePath, splitArchivePath } from '../archivePath.js'
import { extensionOf, fromTemplate } from '../filenameDate.js'
import { acceptPending, browseArchive, pendingFileUrl, rejectPending, retryPending } from '../api.js'
import { formatDocDate } from '../time.js'
import { formatDuration } from '../processingSteps.js'
import { settingsState } from '../settingsStore.js'

const props = defineProps({
  item: { type: Object, required: true },
})

// accepted: { id, dir, filename } once the server has moved the file.
const emit = defineEmits(['accepted', 'rejected', 'reprocess', 'delete'])

// --- destination folder ---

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
const suggestedDir = dir.value
const suggestedFilename = props.item.suggestedFilename ?? ''
const filename = ref(suggestedFilename)
const dirChanged = computed(() => dir.value !== suggestedDir)
const filenameChanged = computed(() => filename.value !== suggestedFilename)
const browsing = ref(false)
const busy = ref(false)
const error = ref('')

const candidates = props.item.candidates ?? []
const dateOptions = props.item.dateOptions ?? []
const neighbors = props.item.neighbors ?? []
const prompts = props.item.prompts ?? []
const exampleFilenames = (candidates[0]?.exampleFilenames ?? []).slice(0, 4)

// Which "Why?" explanations are open.
const why = reactive({ folder: false, date: false, name: false })
const showTech = ref(false)
const openPrompt = ref(null)
const menuOpen = ref(false)

// Several archives, none picked yet: there is no folder to list.
const noArchive = computed(() => several.value && !destArchive.value)

// The archive the document goes into, by name (with a single archive, that
// one), and the folder inside it, for "Will be filed in … as …".
const targetArchive = computed(() => (several.value ? destArchive.value : settingsState.archives[0]?.name ?? ''))
const targetPath = computed(() => {
  const folder = destSub.value.trim().replace(/^\/+|\/+$/g, '')
  const name = filename.value.trim() || '…'
  return folder && folder !== '.' ? `${folder}/${name}` : name
})

// --- what the destination folder already holds ---

const folder = reactive({ loading: false, exists: true, files: [], error: '' })
const showFiles = ref(false)
const maxFilesShown = 40
let folderRequest = 0
let folderTimer = null

function folderPath() {
  const d = dir.value.trim().replace(/^\/+|\/+$/g, '')
  return d === '.' ? '' : d
}

async function loadFolder() {
  const mine = ++folderRequest
  if (noArchive.value) {
    Object.assign(folder, { files: [], exists: true, error: '', loading: false })
    return
  }
  folder.loading = true
  try {
    const res = await browseArchive(folderPath(), { stats: false })
    if (mine !== folderRequest) return
    folder.files = (res.entries ?? []).filter((e) => !e.isDir)
    folder.exists = true
    folder.error = ''
  } catch (e) {
    if (mine !== folderRequest) return
    folder.files = []
    // "not a directory" means the folder doesn't exist yet: normal for a
    // suggestion that creates a new one.
    const missing = /not a directory/i.test(e.message || '')
    folder.exists = !missing
    folder.error = missing ? '' : e.message || 'Could not list the folder.'
  } finally {
    if (mine === folderRequest) folder.loading = false
  }
}

watch(
  dir,
  () => {
    clearTimeout(folderTimer)
    folderTimer = setTimeout(loadFolder, 250)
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
const clash = computed(() => folder.files.some((f) => f.name === filename.value.trim()))

// --- date and filename ---

// A file already in the folder can serve as the template for the filename:
// its name is kept and only its date is swapped for the one picked here.
const template = ref('')
const extension = extensionOf(suggestedFilename) || extensionOf(props.item.sourcePath ?? '') || '.pdf'
const templated = (date) => fromTemplate(template.value, date, extension)

// The date chip in effect follows the filename itself: picking a chip sets
// the filename, editing the name away from every option clears it.
const activeDateOption = computed(() => {
  const name = filename.value.trim()
  return dateOptions.find((o) => o.filename === name || (template.value && templated(o.date) === name))
})
const suggestedDate = dateOptions.find((o) => o.filename === suggestedFilename)?.date ?? props.item.docDate ?? ''
const pickedDate = ref(suggestedDate)
const currentDate = computed(() => (activeDateOption.value ? activeDateOption.value.date : pickedDate.value))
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

function chooseFolder(p) {
  dir.value = p
  browsing.value = false
}

const pct = (p) => `${Math.round((p ?? 0) * 100)}%`

const confidence = computed(() => {
  const c = props.item.confidence ?? 0
  if (c >= 0.8) return { label: 'High confidence', tone: 'pill-ok' }
  if (c >= 0.5) return { label: 'Medium confidence', tone: 'pill-warn' }
  return { label: 'Low confidence — please check', tone: 'pill-err' }
})

// --- actions ---

async function accept() {
  if (busy.value) return
  if (noArchive.value) {
    error.value = 'Choose the archive to file it into.'
    return
  }
  if (!filename.value.trim()) {
    error.value = 'The filename cannot be empty.'
    return
  }
  error.value = ''
  busy.value = true
  try {
    const d = dir.value.trim()
    const f = filename.value.trim()
    await acceptPending(props.item.id, d, f)
    emit('accepted', { id: props.item.id, dir: d, filename: f })
  } catch (e) {
    error.value = e.message || 'Could not file the document.'
    busy.value = false
  }
}

async function reprocess() {
  menuOpen.value = false
  error.value = ''
  busy.value = true
  try {
    await retryPending(props.item.id)
    emit('reprocess', props.item.id)
  } catch (e) {
    error.value = e.message || 'Could not reprocess.'
    busy.value = false
  }
}

async function reject() {
  error.value = ''
  busy.value = true
  try {
    await rejectPending(props.item.id)
    emit('rejected', props.item.id)
  } catch (e) {
    error.value = e.message || 'Could not set it aside.'
    busy.value = false
  }
}

// Technical details: each model call, request and response.
const plural = (n, word) => `${n.toLocaleString()} ${word}${n === 1 ? '' : 's'}`

// The request's settings besides the prompt, as "name value" pairs.
function promptSettings(p) {
  const o = p.options ?? {}
  const order = ['format', 'temperature', 'num_ctx', 'num_predict', 'think']
  const keys = [...order.filter((k) => k in o), ...Object.keys(o).filter((k) => !order.includes(k))]
  return keys.map((k) => `${k} ${o[k]}`)
}

// Things worth knowing when tuning the prompt: the answer was cut off, or
// the prompt filled the model's context window.
function promptWarnings(p) {
  const out = []
  const o = p.options ?? {}
  if (p.doneReason === 'length') {
    out.push(`The response was cut off: it hit the length limit${o.num_predict ? ` (num_predict ${o.num_predict})` : ''} before it was complete.`)
  }
  if (o.num_ctx && p.promptTokens && p.promptTokens + (p.responseTokens ?? 0) >= o.num_ctx) {
    out.push(`The prompt filled the context window (${plural(p.promptTokens, 'token')} of num_ctx ${o.num_ctx}), so part of it may have been dropped.`)
  }
  return out
}

// "4.2 s · 96 tokens" for the list.
function promptSummary(p) {
  return [p.durationMs ? formatDuration(p.durationMs) : '', p.responseTokens ? plural(p.responseTokens, 'token') : '']
    .filter(Boolean)
    .join(' · ')
}

// Whether the call's outcome was kept (documents read before that have only the prompt).
const recorded = (p) => !!(p.response || p.error || p.durationMs)

function requestText(p) {
  const head = [`Model: ${p.model || 'unknown'}`]
  const settings = promptSettings(p)
  if (settings.length) head.push(`Settings: ${settings.join(', ')}`)
  if (p.promptTokens) head.push(`Prompt tokens: ${p.promptTokens}`)
  return `${head.join('\n')}\n\n${p.text}`
}

function responseText(p) {
  const head = []
  if (p.doneReason) head.push(`Stopped: ${p.doneReason}`)
  if (p.responseTokens) head.push(`Response tokens: ${p.responseTokens}`)
  if (p.durationMs) head.push(`Took: ${formatDuration(p.durationMs)}`)
  if (p.error) head.push(`Error: ${p.error}`)
  const body = p.response || (recorded(p) ? '(empty response)' : '(not recorded)')
  return head.length ? `${head.join('\n')}\n\n${body}` : body
}

// Both, as Markdown, ready to paste into a conversation about the prompt.
function exchangeText(p) {
  const fence = (t) => '```\n' + t + '\n```'
  return `# ${p.name}\n\n## Request\n\n${fence(requestText(p))}\n\n## Response\n\n${fence(responseText(p))}\n`
}

const copied = ref('')
async function copy(what) {
  const p = openPrompt.value
  const text = what === 'request' ? p.text : what === 'response' ? p.response ?? '' : exchangeText(p)
  try {
    await navigator.clipboard.writeText(text)
    copied.value = what
    setTimeout(() => copied.value === what && (copied.value = ''), 1500)
  } catch {
    // Clipboard access can be denied (plain http); the text is selectable.
  }
}

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)
const acceptKey = isMac ? '⌘↵' : 'Ctrl+↵'

defineExpose({ accept })
</script>

<template>
  <form class="decision" @submit.prevent="accept">
    <header class="d-head">
      <div class="d-title">
        <h2>{{ item.docType || 'Document' }}</h2>
        <span class="pill" :class="confidence.tone" :title="`The suggestion is ${pct(item.confidence)} sure`">
          <span class="dot" />{{ confidence.label }}
        </span>
      </div>
      <div class="d-menu" @keydown.esc="menuOpen = false">
        <button type="button" class="btn btn-ghost btn-sm btn-icon" aria-label="More actions" :aria-expanded="menuOpen" @click="menuOpen = !menuOpen">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.8" /><circle cx="12" cy="12" r="1.8" /><circle cx="19" cy="12" r="1.8" /></svg>
        </button>
        <div v-if="menuOpen" class="menu card" role="menu" @mouseleave="menuOpen = false">
          <a class="menu-item" role="menuitem" :href="pendingFileUrl(item.id)" target="_blank" rel="noopener" @click="menuOpen = false">
            <Icon name="external" /> Open document in new tab
          </a>
          <button type="button" class="menu-item" role="menuitem" :disabled="busy" @click="reprocess">
            <Icon name="refresh" /> Suggest again
          </button>
        </div>
      </div>
    </header>

    <p v-if="item.summary" class="summary">{{ item.summary }}</p>
    <p class="source faint">
      Arrived as <span class="mono">{{ item.sourcePath }}</span>
    </p>

    <!-- 1. Folder -->
    <section class="step">
      <div class="step-head">
        <span class="step-label"><Icon name="folder" :size="15" /> {{ several ? 'Archive and folder' : 'Folder' }}</span>
        <span class="step-tools">
          <button v-if="dirChanged" type="button" class="link-btn small" :disabled="busy" @click="resetDir">Reset</button>
          <button v-if="neighbors.length || candidates.length" type="button" class="why-btn" :aria-expanded="why.folder" @click="why.folder = !why.folder">
            <Icon name="info" :size="14" /> Why?
          </button>
        </span>
      </div>

      <div v-if="candidates.length > 1" class="chips">
        <button
          v-for="c in candidates"
          :key="c.dir"
          type="button"
          class="chip"
          :class="{ selected: dir === c.dir }"
          :disabled="busy"
          @click="dir = c.dir"
        >
          <ArchivePath :path="c.dir" />
        </button>
      </div>

      <div class="dest">
        <select
          v-if="several"
          v-model="destArchive"
          aria-label="Archive"
          :class="{ invalid: error && noArchive }"
          :disabled="busy"
        >
          <option value="" disabled>Archive…</option>
          <option v-for="a in archives" :key="a" :value="a">{{ a }}</option>
        </select>
        <input
          v-model="destSub"
          type="text"
          class="mono"
          aria-label="Folder in the archive"
          placeholder="top level of the archive"
          :disabled="busy"
          spellcheck="false"
        />
        <button type="button" class="btn" :disabled="busy" @click="browsing = true">Browse…</button>
      </div>

      <div v-if="why.folder" class="why">
        <p>
          Docifier compared this document with the ones already in your archive. The folders below hold the most
          similar documents.
        </p>
        <table v-if="candidates.length" class="why-table">
          <thead><tr><th>Folder</th><th class="num">Similar docs</th><th class="num">Match</th></tr></thead>
          <tbody>
            <tr v-for="c in candidates" :key="c.dir">
              <td><ArchivePath :path="c.dir" /></td>
              <td class="num">{{ c.count }}</td>
              <td class="num">{{ pct(c.score) }}</td>
            </tr>
          </tbody>
        </table>
        <template v-if="neighbors.length">
          <h4>Most similar documents</h4>
          <ul class="why-list">
            <li v-for="n in neighbors" :key="n.path">
              <span class="num">{{ pct(n.score) }}</span>
              <ArchivePath class="mono" :path="n.path" />
            </li>
          </ul>
        </template>
      </div>

      <div class="folder-state">
        <template v-if="noArchive"><span class="faint">Choose an archive to see what's in the folder.</span></template>
        <template v-else-if="folder.loading"><span class="spinner" /> <span class="faint">Looking at the folder…</span></template>
        <template v-else-if="folder.error"><span class="error-text">{{ folder.error }}</span></template>
        <template v-else-if="!folder.exists">
          <Icon name="plus" :size="14" /> <span>New folder — it will be created when you accept.</span>
        </template>
        <template v-else>
          <button type="button" class="link-btn small" :aria-expanded="showFiles" @click="showFiles = !showFiles">
            {{ showFiles ? 'Hide' : 'Show' }} the {{ folder.files.length }} file{{ folder.files.length === 1 ? '' : 's' }} already in this folder
          </button>
        </template>
      </div>
      <ul v-if="showFiles && folder.exists && !folder.loading && shownFiles.length" class="file-list">
        <li v-for="f in shownFiles" :key="f.path" :class="{ clash: f.name === filename.trim(), template: usingTemplate && template === f.name }">
          <span class="file-name mono">{{ f.name }}</span>
          <button
            type="button"
            class="template-btn"
            :disabled="busy"
            :title="`Name this document like ${f.name}, with the date picked below`"
            @click="useTemplate(f.name)"
          >Name like this</button>
        </li>
        <li v-if="hiddenFiles" class="faint">… and {{ hiddenFiles }} more</li>
      </ul>
    </section>

    <!-- 2. Date -->
    <section v-if="dateOptions.length > 1" class="step">
      <div class="step-head">
        <span class="step-label"><Icon name="calendar" :size="15" /> Document date</span>
        <button type="button" class="why-btn" :aria-expanded="why.date" @click="why.date = !why.date">
          <Icon name="info" :size="14" /> Why?
        </button>
      </div>
      <div class="chips">
        <button
          v-for="o in dateOptions"
          :key="o.date || 'none'"
          type="button"
          class="chip"
          :class="{ selected: activeDateOption === o }"
          :disabled="busy"
          :title="o.label || ''"
          @click="pickDate(o)"
        >
          {{ o.date ? formatDocDate(o.date) : 'No date' }}
          <span v-if="o.date && o.label" class="sub">{{ o.label }}</span>
        </button>
      </div>
      <div v-if="why.date" class="why">
        <p>
          These dates were found in the document's text. The language model rated how likely each one is the date
          to file it under; billing periods and similar ranges count less. The date goes into the filename in the
          style the folder already uses.
        </p>
        <table class="why-table">
          <thead><tr><th>Date</th><th>What it is</th><th class="num">Likelihood</th></tr></thead>
          <tbody>
            <tr v-for="o in dateOptions.filter((o) => o.date)" :key="o.date">
              <td class="mono">{{ o.date }}</td>
              <td>{{ o.label || '—' }}</td>
              <td class="num">{{ o.probability > 0 ? pct(o.probability) : '—' }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <!-- 3. Filename -->
    <section class="step">
      <div class="step-head">
        <label class="step-label" :for="`file-${item.id}`"><Icon name="file" :size="15" /> Filename</label>
        <span class="step-tools">
          <button v-if="filenameChanged" type="button" class="link-btn small" :disabled="busy" @click="resetFilename">Reset</button>
          <button v-if="exampleFilenames.length" type="button" class="why-btn" :aria-expanded="why.name" @click="why.name = !why.name">
            <Icon name="info" :size="14" /> Why?
          </button>
        </span>
      </div>
      <input
        :id="`file-${item.id}`"
        v-model="filename"
        type="text"
        class="mono"
        :class="{ invalid: (error && !filename.trim()) || clash }"
        :disabled="busy"
        spellcheck="false"
      />
      <p v-if="clash" class="error-text field-msg">
        A file with this name is already in the folder. Change the name to file it.
      </p>
      <p v-else-if="usingTemplate" class="field-hint">
        Named like <span class="mono">{{ template }}</span>; picking another date keeps that pattern.
      </p>
      <div v-if="why.name" class="why">
        <p>
          The descriptive part was written by the language model, following how similar documents are named. The
          date and its format are taken from the files in the folder. Examples it followed:
        </p>
        <ul class="why-list">
          <li v-for="f in exampleFilenames" :key="f" class="mono">{{ f }}</li>
        </ul>
      </div>
    </section>

    <div class="result">
      <span class="result-label">
        <template v-if="targetArchive">Will be filed in <strong>“{{ targetArchive }}”</strong> as:</template>
        <template v-else>Choose an archive to file it in.</template>
      </span>
      <div class="result-path mono">{{ targetPath }}</div>
    </div>

    <p v-if="error" class="alert alert-danger" role="alert"><Icon name="alert" /> <span class="alert-body">{{ error }}</span></p>

    <div class="actions">
      <button type="submit" class="btn btn-primary btn-lg" :disabled="busy || clash">
        <Icon name="check" /> {{ busy ? 'Filing…' : 'Accept' }}
        <span class="kbd">{{ acceptKey }}</span>
      </button>
      <button
        type="button"
        class="btn btn-lg"
        :disabled="busy"
        title="Leave it in your inbox folder without filing it. You can bring it back later."
        @click="reject"
      >Don't file</button>
      <button
        type="button"
        class="btn btn-lg btn-danger-ghost"
        :disabled="busy"
        title="Delete the scan from your inbox folder, e.g. if it was scanned with the wrong settings or came out unreadable."
        @click="emit('delete', item)"
      ><Icon name="trash" /> Delete</button>
    </div>

    <details v-if="prompts.length" class="tech" :open="showTech" @toggle="showTech = $event.target.open">
      <summary>Technical details</summary>
      <p class="faint">Each call to the language model for this suggestion: what it was asked, and what it answered.</p>
      <ul>
        <li v-for="p in prompts" :key="p.name">
          <button type="button" class="link-btn" @click="openPrompt = p; copied = ''">{{ p.name }}</button>
          <span v-if="p.model" class="faint"> · {{ p.model }}</span>
          <span v-if="promptSummary(p)" class="faint"> · {{ promptSummary(p) }}</span>
          <span v-if="p.error" class="tech-failed" :title="p.error"> · <Icon name="alert" :size="12" /> failed</span>
          <span v-else-if="promptWarnings(p).length" class="tech-warn" :title="promptWarnings(p).join(' ')"> · <Icon name="alert" :size="12" /> check</span>
        </li>
      </ul>
    </details>

    <ArchiveFolderPicker v-if="browsing" :start="dir" @select="chooseFolder" @close="browsing = false" />

    <Teleport to="body">
      <div v-if="openPrompt" class="modal-overlay" @click.self="openPrompt = null">
        <div class="modal modal-wide" role="dialog" aria-modal="true" :aria-label="openPrompt.name" tabindex="-1" @keydown.esc="openPrompt = null">
          <div class="modal-header">
            <h2>{{ openPrompt.name }} <span v-if="openPrompt.model" class="faint">· {{ openPrompt.model }}</span></h2>
            <div class="page-actions">
              <button
                type="button"
                class="btn btn-sm"
                title="Request and response as Markdown, e.g. to discuss the prompt"
                @click="copy('both')"
              >{{ copied === 'both' ? 'Copied' : 'Copy both' }}</button>
              <button type="button" class="btn btn-sm" @click="openPrompt = null">Close</button>
            </div>
          </div>
          <div class="modal-body exchange">
            <section class="exchange-pane" aria-label="Request">
              <div class="pane-head">
                <h3>Request</h3>
                <button type="button" class="btn btn-sm btn-ghost" @click="copy('request')">{{ copied === 'request' ? 'Copied' : 'Copy' }}</button>
              </div>
              <p class="pane-meta faint">
                <span v-for="s in promptSettings(openPrompt)" :key="s" class="chip mono">{{ s }}</span>
                <span v-if="openPrompt.promptTokens">{{ plural(openPrompt.promptTokens, 'token') }}</span>
              </p>
              <pre class="prompt-text">{{ openPrompt.text }}</pre>
            </section>

            <section class="exchange-pane" aria-label="Response">
              <div class="pane-head">
                <h3>Response</h3>
                <button
                  v-if="openPrompt.response"
                  type="button"
                  class="btn btn-sm btn-ghost"
                  @click="copy('response')"
                >{{ copied === 'response' ? 'Copied' : 'Copy' }}</button>
              </div>
              <p class="pane-meta faint">
                <span v-if="openPrompt.responseTokens">{{ plural(openPrompt.responseTokens, 'token') }}</span>
                <span v-if="openPrompt.durationMs">{{ formatDuration(openPrompt.durationMs) }}</span>
                <span v-if="openPrompt.doneReason">stopped: <span class="mono">{{ openPrompt.doneReason }}</span></span>
              </p>
              <p v-if="openPrompt.error" class="pane-alert pane-err">
                <Icon name="alert" :size="14" /> <span>{{ openPrompt.error }}</span>
              </p>
              <p v-for="w in promptWarnings(openPrompt)" :key="w" class="pane-alert pane-warn">
                <Icon name="alert" :size="14" /> <span>{{ w }}</span>
              </p>
              <pre v-if="openPrompt.response" class="prompt-text">{{ openPrompt.response }}</pre>
              <p v-else-if="recorded(openPrompt)" class="faint">The model returned no text.</p>
              <p v-else class="faint">
                Not recorded: this document was read before Docifier kept the model's responses.
                Use “Suggest again” in the menu above to see one.
              </p>
              <details v-if="openPrompt.thinking" class="thinking">
                <summary>Hidden “thinking” output</summary>
                <pre class="prompt-text">{{ openPrompt.thinking }}</pre>
              </details>
            </section>
          </div>
        </div>
      </div>
    </Teleport>
  </form>
</template>

<style scoped>
.decision {
  display: flex;
  flex-direction: column;
  gap: 1rem;
}

.d-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 0.6rem;
}

.d-title {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 0.4rem 0.7rem;
  min-width: 0;
}

.d-title h2 {
  font-size: 1.15rem;
  text-transform: capitalize;
}

.d-menu {
  position: relative;
  flex: none;
}

.menu {
  position: absolute;
  right: 0;
  top: calc(100% + 4px);
  min-width: 230px;
  padding: 0.3rem;
  box-shadow: var(--shadow-lg);
  z-index: 30;
}

.menu-item {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  width: 100%;
  padding: 0.45rem 0.6rem;
  border: 0;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--text);
  font-size: 0.86rem;
  text-align: left;
  text-decoration: none;
  cursor: pointer;
}

.menu-item:hover {
  background: var(--surface-muted);
}

.summary {
  margin: -0.4rem 0 0;
  color: var(--text-muted);
  font-size: 0.9rem;
}

.source {
  margin: -0.6rem 0 0;
  font-size: 0.78rem;
  overflow-wrap: anywhere;
}

.step {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  padding-top: 0.9rem;
  border-top: 1px solid var(--border);
}

.step-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.5rem;
}

.step-label {
  display: inline-flex;
  align-items: center;
  gap: 0.4rem;
  font-size: 0.82rem;
  font-weight: 650;
  color: var(--text);
}

.step-label .icon {
  color: var(--text-faint);
}

.step-tools {
  display: inline-flex;
  align-items: center;
  gap: 0.7rem;
}

.small {
  font-size: 0.78rem;
}

.why-btn {
  display: inline-flex;
  align-items: center;
  gap: 0.25rem;
  padding: 0.1rem 0.45rem;
  border: 1px solid transparent;
  border-radius: 999px;
  background: none;
  color: var(--text-muted);
  font-size: 0.76rem;
  font-weight: 560;
  cursor: pointer;
}

.why-btn:hover,
.why-btn[aria-expanded='true'] {
  border-color: var(--border);
  background: var(--surface-muted);
  color: var(--text);
}

.why {
  padding: 0.7rem 0.85rem;
  border-radius: var(--radius-sm);
  background: var(--surface-muted);
  font-size: 0.8rem;
  color: var(--text-muted);
}

.why p {
  margin: 0 0 0.5rem;
}

.why h4 {
  margin: 0.7rem 0 0.3rem;
  font-size: 0.72rem;
  text-transform: uppercase;
  letter-spacing: 0.04em;
  color: var(--text-faint);
}

.why-table {
  width: 100%;
  border-collapse: collapse;
}

.why-table th {
  text-align: left;
  font-weight: 600;
  font-size: 0.72rem;
  color: var(--text-faint);
  padding: 0.15rem 0.3rem 0.25rem 0;
}

.why-table td {
  padding: 0.2rem 0.3rem 0.2rem 0;
  color: var(--text);
  border-top: 1px solid var(--border);
  vertical-align: top;
}

.num {
  text-align: right;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.why-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 0.15rem;
  color: var(--text);
}

.why-list li {
  display: flex;
  gap: 0.6rem;
  overflow-wrap: anywhere;
}

.why-list .num {
  width: 2.6rem;
  flex: none;
  color: var(--text-muted);
}

.dest {
  display: flex;
  gap: 0.4rem;
}

.dest input {
  flex: 1;
  min-width: 0;
}

.dest select {
  max-width: 35%;
}

.folder-state {
  display: flex;
  align-items: center;
  gap: 0.4rem;
  font-size: 0.8rem;
  color: var(--text-muted);
}

.file-list {
  list-style: none;
  margin: 0;
  padding: 0.3rem 0.5rem;
  max-height: 12rem;
  overflow-y: auto;
  background: var(--surface-muted);
  border-radius: var(--radius-sm);
  font-size: 0.8rem;
}

.file-list li {
  display: flex;
  align-items: baseline;
  gap: 0.5rem;
  padding: 0.12rem 0;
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

.file-list li.clash .file-name {
  color: var(--danger);
  font-weight: 600;
}

.template-btn {
  flex: none;
  padding: 0.02rem 0.45rem;
  border: 1px solid var(--border-strong);
  border-radius: 999px;
  background: var(--surface);
  color: var(--text-muted);
  font-size: 0.72rem;
  cursor: pointer;
  opacity: 0;
}

.file-list li:hover .template-btn,
.template-btn:focus-visible {
  opacity: 1;
}

@media (hover: none) {
  .template-btn {
    opacity: 1;
  }
}

.field-msg {
  margin-top: -0.2rem;
  font-size: 0.8rem;
}

.result {
  display: flex;
  flex-direction: column;
  gap: 0.2rem;
  padding: 0.75rem 0.9rem;
  border-radius: var(--radius);
  background: var(--surface-muted);
  border: 1px dashed var(--border-strong);
  font-size: 0.78rem;
}

.result-path {
  font-size: 0.86rem;
  font-weight: 600;
  color: var(--text);
  overflow-wrap: anywhere;
}

.result-label {
  color: var(--text-muted);
}

.result-label strong {
  color: var(--text);
}

.actions {
  display: flex;
  gap: 0.5rem;
  flex-wrap: wrap;
}

.actions .btn-primary {
  flex: 1;
}

.actions .kbd {
  margin-left: 0.3rem;
}

.tech {
  font-size: 0.82rem;
  color: var(--text-muted);
  border-top: 1px solid var(--border);
  padding-top: 0.8rem;
}

.tech summary {
  cursor: pointer;
  font-weight: 560;
}

.tech p {
  margin: 0.4rem 0;
}

.tech ul {
  margin: 0;
  padding-left: 1.1rem;
}

.tech-failed {
  color: var(--danger);
}

.tech-warn {
  color: var(--warning);
}

.tech-failed .icon,
.tech-warn .icon {
  vertical-align: -1px;
}

.exchange {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 0;
  padding: 0;
  overflow: hidden;
}

.exchange-pane {
  min-width: 0;
  min-height: 0;
  overflow: auto;
  padding: 0.9rem 1.1rem 1.1rem;
}

.exchange-pane + .exchange-pane {
  border-left: 1px solid var(--border);
}

.pane-head {
  position: sticky;
  top: -0.9rem;
  margin: -0.9rem -1.1rem 0;
  padding: 0.7rem 1.1rem 0.4rem;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.5rem;
  background: var(--surface);
}

.pane-head h3 {
  margin: 0;
  font-size: 0.75rem;
  font-weight: 650;
  letter-spacing: 0.05em;
  text-transform: uppercase;
  color: var(--text-muted);
}

.pane-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.3rem 0.6rem;
  margin: 0.1rem 0 0.7rem;
  font-size: 0.76rem;
}

.pane-meta:empty {
  display: none;
}

.chip {
  padding: 0.05rem 0.4rem;
  border-radius: 999px;
  background: var(--surface-muted);
  border: 1px solid var(--border);
  font-size: 0.72rem;
}

.pane-alert {
  display: flex;
  align-items: flex-start;
  gap: 0.4rem;
  margin: 0 0 0.7rem;
  padding: 0.5rem 0.65rem;
  border-radius: var(--radius-sm);
  font-size: 0.8rem;
  overflow-wrap: anywhere;
}

.pane-alert .icon {
  flex: none;
  margin-top: 0.1rem;
}

.pane-err {
  background: var(--danger-soft);
  color: var(--danger);
}

.pane-warn {
  background: var(--warning-soft);
  color: var(--warning);
}

.thinking {
  margin-top: 0.9rem;
  font-size: 0.8rem;
  color: var(--text-muted);
}

.thinking summary {
  cursor: pointer;
  margin-bottom: 0.4rem;
}

@media (max-width: 760px) {
  .exchange {
    grid-template-columns: 1fr;
    grid-template-rows: auto auto;
    overflow: auto;
  }

  .exchange-pane {
    overflow: visible;
  }

  .exchange-pane + .exchange-pane {
    border-left: 0;
    border-top: 1px solid var(--border);
  }

  .pane-head {
    position: static;
  }
}

.prompt-text {
  margin: 0;
  font-family: var(--font-mono);
  font-size: 0.8rem;
  line-height: 1.5;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
</style>
