<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import FolderPicker from '../components/FolderPicker.vue'
import { browse, saveSettings } from '../api.js'
import { settingsState, applySettings, refreshSettings } from '../settingsStore.js'

const maxFolders = 10

// Step 1 is where the data lives: "local" (folders on the server) or
// "owncloud" (folders in the user's ownCloud, so its connection comes first).
// Older setups with some folders in each place show up as "mixed" and keep
// working; picking one of the two choices moves them all.
// Each choice keeps its own lists of folders, so switching back and forth
// loses nothing. A folder is { kind, path, name }: with several in a list each
// is shown under its name, so suggestions read like "Family/Finance".
const row = (kind) => ({ kind, path: '', name: '' })
const blankLists = (kind) => ({ uploads: [row(kind)], archives: [row(kind)] })

const form = reactive({
  mode: 'local',
  lists: { local: blankLists('local'), owncloud: blankLists('owncloud'), mixed: blankLists('local') },
  owncloud: { url: '', username: '', password: '' },
})
const hadMixed = ref(false)

const saving = ref(false)
const saveError = ref('')
const saved = ref(false)
const testing = ref(false)
const testResult = ref(null) // { ok, message }

// A user who has set nothing up yet gets a short welcome; anyone missing a
// kind of folder gets the warning below.
const isWizard = computed(() => settingsState.uploads.length === 0 && settingsState.archives.length === 0 && !settingsState.owncloud.url)
const passwordSet = computed(() => settingsState.owncloud.passwordSet)

const lists = computed(() => form.lists[form.mode])
const kindOf = (r) => (form.mode === 'mixed' ? r.kind : form.mode)
const usesOwnCloud = computed(() => [...lists.value.uploads, ...lists.value.archives].some((r) => kindOf(r) === 'owncloud'))

// A blank password falls back to the saved one on the server, but only while
// the URL and username are those that were saved.
const connectionReady = computed(() => {
  const c = form.owncloud
  const sameAsSaved = c.url.trim() === settingsState.owncloud.url && c.username.trim() === settingsState.owncloud.username
  return !!c.url.trim() && !!c.username.trim() && (!!c.password || (passwordSet.value && sameAsSaved))
})
const connection = computed(() => ({ ...form.owncloud }))

function loadForm() {
  const s = settingsState
  const all = [...s.uploads, ...s.archives]
  const kinds = new Set(all.map((f) => f.kind))
  hadMixed.value = s.configured && kinds.size > 1
  const mode = hadMixed.value ? 'mixed' : (kinds.values().next().value ?? 'local')
  const copy = (list) => list.map((f) => ({ kind: f.kind, path: f.path, name: f.name ?? '' }))
  form.lists = { local: blankLists('local'), owncloud: blankLists('owncloud'), mixed: blankLists('local') }
  if (s.uploads.length) form.lists[mode].uploads = copy(s.uploads)
  if (s.archives.length) form.lists[mode].archives = copy(s.archives)
  form.mode = mode
  form.owncloud.url = s.owncloud.url
  form.owncloud.username = s.owncloud.username
  form.owncloud.password = ''
}

function chooseMode(mode) {
  form.mode = mode
  testResult.value = null
  saved.value = false
}

function addFolder(which) {
  const list = lists.value[which]
  if (list.length < maxFolders) list.push(row(form.mode === 'owncloud' ? 'owncloud' : 'local'))
}

function removeFolder(which, i) {
  const list = lists.value[which]
  if (list.length > 1) list.splice(i, 1)
}

// What a folder will be called if its name is left empty: the last part of its path.
function suggestedName(r) {
  const parts = r.path.replace(/\\/g, '/').split('/').filter(Boolean)
  return parts.length ? parts[parts.length - 1].replace(/^\.+/, '') || 'folder' : r.path.trim() === '/' ? 'folder' : ''
}

async function testConnection() {
  testing.value = true
  testResult.value = null
  try {
    const res = await browse({ kind: 'owncloud', path: '', owncloud: connection.value })
    const n = (res.entries ?? []).length
    testResult.value = { ok: true, message: `Connected — ${n} folder${n === 1 ? '' : 's'} found at the top level.` }
  } catch (e) {
    testResult.value = { ok: false, message: e.message || 'Could not connect.' }
  } finally {
    testing.value = false
  }
}

// A row left empty is no folder yet and is skipped (so the connection can be
// saved on its own); the top of an ownCloud account is written "/".
function payload(list) {
  const rows = list.filter((r) => r.path.trim())
  return rows.map((r) => ({ kind: kindOf(r), path: r.path.trim(), name: rows.length > 1 ? r.name.trim() : '' }))
}

async function save() {
  saving.value = true
  saveError.value = ''
  saved.value = false
  try {
    const result = await saveSettings({
      uploads: payload(lists.value.uploads),
      archives: payload(lists.value.archives),
      owncloud: usesOwnCloud.value ? { ...form.owncloud } : {},
    })
    applySettings(result)
    loadForm() // shows the names that were worked out
    saved.value = true
  } catch (e) {
    saveError.value = e.message || 'Failed to save settings.'
  } finally {
    saving.value = false
  }
}

onMounted(async () => {
  if (!settingsState.loaded) await refreshSettings()
  loadForm()
})

const sections = [
  {
    which: 'uploads',
    title: 'Upload folders',
    hint: 'Where your scanners write new PDFs. Missing folders are created.',
    add: 'Add an upload folder',
    local: ['/path/to/scanner/upload', '/path/to/another/scanner'],
    cloud: ['Scans', 'Scans/Hall'],
  },
  {
    which: 'archives',
    title: 'Archive folders',
    hint: 'The roots of your existing, already-organized document archives. They must exist.',
    add: 'Add an archive folder',
    local: ['/path/to/existing/archive', '/path/to/another/archive'],
    cloud: ['Documents/Archive', 'Documents/Work'],
  },
]
</script>

<template>
  <div>
    <div v-if="isWizard" class="welcome card">
      <h1>Welcome to Docifier</h1>
      <p>
        Before it can watch for scans and suggest where to file them, it needs to know where your
        scanner puts new files and where your document archive is. You can change all of this again
        later from Settings.
      </p>
    </div>
    <h1 v-else>Settings</h1>

    <p v-if="settingsState.problem" class="problem card">
      A folder can't be used right now: {{ settingsState.problem }}
    </p>

    <p v-if="settingsState.warning" class="warning card" role="status">
      <strong>Warning:</strong> {{ settingsState.warning }}
    </p>

    <form class="steps" @submit.prevent="save">
      <!-- 1. Where is the data? -->
      <section class="card step">
        <h2><span class="num">1</span> Where are your documents?</h2>
        <div class="choices" role="radiogroup" aria-label="Where your documents are">
          <label class="choice" :class="{ on: form.mode === 'local' }">
            <input type="radio" name="mode" :checked="form.mode === 'local'" @change="chooseMode('local')" />
            <span class="choice-title">On the server</span>
            <span class="choice-text">Folders on the machine docifier runs on, or mounted into it.</span>
          </label>
          <label class="choice" :class="{ on: form.mode === 'owncloud' }">
            <input type="radio" name="mode" :checked="form.mode === 'owncloud'" @change="chooseMode('owncloud')" />
            <span class="choice-title">In my ownCloud</span>
            <span class="choice-text">Folders in your ownCloud, reached over WebDAV.</span>
          </label>
          <label v-if="hadMixed" class="choice" :class="{ on: form.mode === 'mixed' }">
            <input type="radio" name="mode" :checked="form.mode === 'mixed'" @change="chooseMode('mixed')" />
            <span class="choice-title">Mixed (as set up before)</span>
            <span class="choice-text">Upload and archive folder are in different places.</span>
          </label>
        </div>
      </section>

      <!-- 2. For ownCloud: the connection comes first. -->
      <section v-if="usesOwnCloud" class="card step">
        <h2><span class="num">2</span> Connect to your ownCloud</h2>
        <div class="field">
          <label for="oc-url">WebDAV URL</label>
          <p class="hint">
            Usually <code>https://your-owncloud/remote.php/dav/files/YOUR-USERNAME/</code> — in
            ownCloud's web interface, Files → Settings shows it. The folders below are relative to it.
          </p>
          <input id="oc-url" v-model="form.owncloud.url" type="text" placeholder="https://cloud.example.com/remote.php/dav/files/alice/" autocomplete="off" spellcheck="false" />
        </div>
        <div class="field">
          <label for="oc-user">ownCloud username</label>
          <input id="oc-user" v-model="form.owncloud.username" type="text" autocomplete="off" spellcheck="false" />
        </div>
        <div class="field">
          <label for="oc-pass">App password</label>
          <p class="hint">
            Create one in ownCloud under Settings → Security → App passwords, so you don't have to
            hand over your real password. It is stored encrypted.
            <template v-if="passwordSet">A password is saved; leave this empty to keep it.</template>
          </p>
          <input
            id="oc-pass"
            v-model="form.owncloud.password"
            type="password"
            :placeholder="passwordSet ? '•••••••• (saved)' : ''"
            autocomplete="new-password"
          />
        </div>
        <p class="note">You can save the connection now and choose the folders later; nothing is processed until there is an upload folder and an archive folder.</p>
        <div class="test">
          <button type="button" class="btn btn-sm" :disabled="!connectionReady || testing" @click="testConnection">
            {{ testing ? 'Connecting…' : 'Test connection' }}
          </button>
          <span v-if="testResult" :class="testResult.ok ? 'success-text' : 'error-text'">{{ testResult.message }}</span>
        </div>
      </section>

      <!-- 3. The folders. -->
      <section class="card step">
        <h2>
          <span class="num">{{ usesOwnCloud ? 3 : 2 }}</span>
          {{ form.mode === 'owncloud' ? 'Choose the folders in your ownCloud' : form.mode === 'mixed' ? 'Choose the folders' : 'Choose the folders on the server' }}
        </h2>

        <p v-if="form.mode !== 'owncloud' && settingsState.localRoot" class="note">
          Folders on the server must be inside <code>{{ settingsState.localRoot }}</code>.
        </p>
        <p v-if="form.mode === 'owncloud'" class="note">Folder names are relative to the WebDAV URL above, like <code>Scans</code> or <code>Documents/Archive</code> (<code>/</code> is the top of your account). Rows left empty are skipped.</p>

        <div v-for="sec in sections" :key="sec.which" class="field">
          <label class="group-title">{{ sec.title }}</label>
          <p class="hint">{{ sec.hint }}</p>

          <div v-for="(r, i) in lists[sec.which]" :key="i" class="folder-row">
            <input
              v-if="lists[sec.which].length > 1"
              v-model="r.name"
              type="text"
              class="name"
              :placeholder="suggestedName(r) || 'Name'"
              :aria-label="`Name of ${sec.title.toLowerCase()} ${i + 1}`"
              maxlength="64"
              autocomplete="off"
              spellcheck="false"
              title="What this folder is called when you have several. Suggestions start with it, like Family/Finance."
            />
            <select v-if="form.mode === 'mixed'" v-model="r.kind" class="kind-select" :aria-label="`Where ${sec.title.toLowerCase()} ${i + 1} is`">
              <option value="local">On the server</option>
              <option value="owncloud">In ownCloud</option>
            </select>
            <input
              v-model="r.path"
              type="text"
              class="path"
              :placeholder="(kindOf(r) === 'owncloud' ? sec.cloud : sec.local)[Math.min(i, 1)]"
              :aria-label="`${sec.title} ${i + 1}`"
              autocomplete="off"
              spellcheck="false"
            />
            <FolderPicker
              v-model="r.path"
              :kind="kindOf(r)"
              :owncloud="connection"
              :disabled="kindOf(r) === 'owncloud' && !connectionReady"
              disabled-reason="Fill in the ownCloud connection above first"
            />
            <button
              type="button"
              class="btn btn-sm remove"
              :disabled="lists[sec.which].length < 2"
              :title="lists[sec.which].length < 2 ? 'At least one folder is needed' : 'Remove this folder'"
              :aria-label="`Remove ${sec.title.toLowerCase()} ${i + 1}`"
              @click="removeFolder(sec.which, i)"
            >×</button>
          </div>

          <button type="button" class="btn btn-sm add" :disabled="lists[sec.which].length >= maxFolders" @click="addFolder(sec.which)">
            + {{ sec.add }}
          </button>
        </div>

        <p v-if="lists.uploads.length > 1 || lists.archives.length > 1" class="note">
          With several folders, each is shown under its name: a suggestion to file into the
          <em>Finance</em> folder of an archive called <em>Family</em> reads <code>Family/Finance</code>.
          Documents already filed keep their place when you add or remove folders.
        </p>
      </section>

      <p v-if="saveError" class="error-text">{{ saveError }}</p>
      <p v-if="saved" class="success-text">Saved — changes are applied immediately, no restart needed.</p>

      <div class="actions">
        <button type="submit" class="btn btn-primary" :disabled="saving">
          {{ saving ? 'Checking and saving…' : 'Save' }}
        </button>
      </div>
    </form>

    <section class="card server">
      <h2>Models</h2>
      <p class="hint">
        These are shared by everyone on this server and set by its administrator.
      </p>
      <dl>
        <dt>Ollama server</dt>
        <dd class="mono">{{ settingsState.models.ollamaHost }}</dd>
        <dt>OCR service</dt>
        <dd class="mono">{{ settingsState.models.ocrHost }}</dd>
        <dt>Suggestion model</dt>
        <dd class="mono">{{ settingsState.models.visionModel }}</dd>
        <dt>Embedding model</dt>
        <dd class="mono">{{ settingsState.models.embedModel }}</dd>
      </dl>
    </section>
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

.problem {
  padding: 0.8rem 1.1rem;
  margin-bottom: 1rem;
  color: var(--danger);
  background: var(--danger-soft);
  border-color: var(--danger-border);
  font-size: 0.88rem;
}

.warning {
  padding: 0.8rem 1.1rem;
  margin-bottom: 1rem;
  color: var(--text);
  background: var(--warning-soft);
  border-color: var(--warning);
  font-size: 0.88rem;
}

.steps {
  display: flex;
  flex-direction: column;
  gap: 1rem;
}

.step {
  padding: 1.3rem 1.6rem 1.5rem;
  display: flex;
  flex-direction: column;
  gap: 1.1rem;
}

.step h2 {
  display: flex;
  align-items: center;
  gap: 0.6rem;
  margin: 0;
  font-size: 1rem;
}

.num {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  border-radius: 50%;
  background: var(--accent-soft);
  color: var(--accent);
  font-size: 0.8rem;
  font-weight: 700;
}

.choices {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(210px, 1fr));
  gap: 0.7rem;
}

.choice {
  display: grid;
  grid-template-columns: auto 1fr;
  column-gap: 0.6rem;
  align-items: start;
  padding: 0.8rem 0.9rem;
  border: 1px solid var(--border);
  border-radius: var(--radius);
  background: var(--surface);
  cursor: pointer;
}

.choice:hover {
  border-color: var(--accent);
}

.choice.on {
  border-color: var(--accent);
  background: var(--accent-soft);
}

.choice input {
  grid-row: 1 / span 2;
  margin-top: 0.2rem;
}

.choice-title {
  font-weight: 650;
  font-size: 0.92rem;
}

.choice-text {
  color: var(--text-muted);
  font-size: 0.8rem;
}

.field > label {
  display: block;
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

.group-title {
  display: block;
  font-size: 0.9rem;
  font-weight: 650;
}

.folder-row {
  display: flex;
  gap: 0.5rem;
  align-items: stretch;
  margin-bottom: 0.5rem;
}

.folder-row .path {
  flex: 1;
  min-width: 0;
}

.folder-row .name {
  flex: 0 0 9rem;
  width: 9rem;
}

.kind-select {
  flex: none;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface);
  color: var(--text);
  font-size: 0.82rem;
  padding: 0 0.4rem;
}

.remove {
  flex: none;
  min-width: 2rem;
  font-size: 1.1rem;
  line-height: 1;
}

.add {
  margin-top: 0.1rem;
}

@media (max-width: 640px) {
  .folder-row {
    flex-wrap: wrap;
  }

  .folder-row .name {
    flex: 1 0 100%;
    width: 100%;
  }
}

.test {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 0.7rem;
}

input[type='text'],
input[type='password'] {
  width: 100%;
  padding: 0.5rem 0.65rem;
  border-radius: var(--radius-sm);
  border: 1px solid var(--border);
  background: var(--surface);
  color: var(--text);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 0.85rem;
}

input[type='text']:focus,
input[type='password']:focus {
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

.server {
  margin-top: 1.4rem;
  padding: 1.2rem 1.6rem;
}

.server h2 {
  font-size: 1rem;
  margin: 0 0 0.2rem;
}

dl {
  margin: 0.4rem 0 0;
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
</style>
