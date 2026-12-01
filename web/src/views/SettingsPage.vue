<script setup>
import { computed, nextTick, reactive, ref, watch } from 'vue'
import { RouterLink, onBeforeRouteLeave, useRoute, useRouter } from 'vue-router'
import FolderPicker from '../components/FolderPicker.vue'
import AddFolderDialog from '../components/AddFolderDialog.vue'
import IndexCard from '../components/IndexCard.vue'
import Icon from '../components/Icon.vue'
import ProcessingStats from '../components/ProcessingStats.vue'
import NamingSettings from '../components/NamingSettings.vue'
import SetupChecklist from '../components/SetupChecklist.vue'
import { browse, browseArchive, resetSmbPassword, saveSettings, saveTextLayer } from '../api.js'
import { settingsState, applySettings } from '../settingsStore.js'
import { refreshStatus, statusState } from '../statusStore.js'
import { confirmDialog, toast } from '../ui.js'

const route = useRoute()
const router = useRouter()

const maxFolders = 10

// The page is split into tabs, each saved on its own: the ownCloud
// connection, the upload (input) folders, the archive folders, how filenames
// are dated, and what the server's administrator set — plus Statistics,
// which only shows how long processing takes. Saving one tab sends the other
// tabs as they were saved, so unsaved edits elsewhere are neither saved nor
// lost.
const tabIds = ['archives', 'inbox', 'filenames', 'owncloud', 'statistics', 'system']
// Earlier names of the tabs, so old links still work.
const oldTabIds = { uploads: 'inbox', connections: 'owncloud', server: 'system' }

// Every folder chooses where it is: on the server, in the user's ownCloud,
// or (upload folders only, if the server offers it) a scanner folder reached
// over SMB, which gets a share and a login of its own when saved. All kinds
// can be mixed. Upload folders are added with a dialog that guides through
// each kind and saves right away; archive rows pick their kind in place. A
// folder is { kind, path, name, smb }: with several in a list each is shown
// under its name, so suggestions read like "Family/Finance". For an SMB
// folder, path is its login (empty until saved) and smb says how the scanner
// reaches it. `saved` remembers what a row was, so switching its kind back
// and forth doesn't lose a saved folder.
const row = (kind) => ({ kind, path: '', name: '', smb: null, saved: null })

const form = reactive({
  uploads: [],
  archives: [row('local')],
  owncloud: { url: '', username: '', password: '' },
})

const saving = ref('') // the tab being saved
const savedTab = ref('') // the tab that was just saved
const saveError = reactive({ connections: '', uploads: '', archives: '' })
const testing = ref(false)
const testResult = ref(null) // { ok, message }
// Scanner logins to show once: just created, or with a new password.
const newLogins = ref([])
const loginsCard = ref(null)
const resetting = ref('')
const copied = ref('')
const addingUpload = ref(false)
// A connection entered in the add-upload dialog, saved with the new folder.
const pendingConn = ref(null)

// Until there is an archive and an inbox folder, the setup checklist leads.
const isWizard = computed(() => settingsState.uploads.length === 0 || settingsState.archives.length === 0)
const passwordSet = computed(() => settingsState.owncloud.passwordSet)

// --- tabs ---

// Without a tab in the address, open the first thing still missing.
function defaultTab() {
  if (!settingsState.archives.length) return 'archives'
  if (!settingsState.uploads.length) return 'inbox'
  return 'archives'
}
const tab = computed(() => (tabIds.includes(route.params.section) ? route.params.section : ''))
watch(
  () => route.params.section,
  (s) => {
    if (route.name === 'settings' && !tabIds.includes(s)) router.replace({ name: 'settings', params: { section: oldTabIds[s] ?? defaultTab() } })
  },
  { immediate: true },
)

// --- the ownCloud connection ---

// Folders browse with the saved connection (a blank password means the saved
// one), so a half-edited connection on the Connections tab doesn't get in
// the way.
const savedConn = computed(() => ({ url: settingsState.owncloud.url, username: settingsState.owncloud.username, password: '' }))
const savedConnReady = computed(() => !!settingsState.owncloud.url && passwordSet.value)
const uploadConn = computed(() => pendingConn.value ?? savedConn.value)
const uploadConnReady = computed(() => !!pendingConn.value || savedConnReady.value)

// The connection being edited. A blank password falls back to the saved one
// on the server, but only while the URL and username are those that were
// saved.
const connectionReady = computed(() => {
  const c = form.owncloud
  const sameAsSaved = c.url.trim() === settingsState.owncloud.url && c.username.trim() === settingsState.owncloud.username
  return !!c.url.trim() && !!c.username.trim() && (!!c.password || (passwordSet.value && sameAsSaved))
})

// The saved folders that are in ownCloud: the connection can't be removed
// while any is.
const ownCloudFolders = computed(() => [
  ...settingsState.uploads.filter((f) => f.kind === 'owncloud').map((f) => ({ name: f.name || f.path, role: 'upload' })),
  ...settingsState.archives.filter((f) => f.kind === 'owncloud').map((f) => ({ name: f.name || f.path, role: 'archive' })),
])

async function testConnection() {
  testing.value = true
  testResult.value = null
  try {
    const res = await browse({ kind: 'owncloud', path: '', owncloud: { ...form.owncloud } })
    const n = (res.entries ?? []).length
    testResult.value = { ok: true, message: `Connected — ${n} folder${n === 1 ? '' : 's'} found at the top level.` }
  } catch (e) {
    testResult.value = { ok: false, message: e.message || 'Could not connect.' }
  } finally {
    testing.value = false
  }
}

async function removeConnection() {
  const ok = await confirmDialog({
    title: 'Remove the ownCloud connection?',
    message: 'Its saved app password is deleted. You can connect again at any time.',
    confirmLabel: 'Remove connection',
    danger: true,
  })
  if (!ok) return
  await save('connections', { owncloud: { url: '', username: '', password: '' } })
}

// --- folders ---

const kindLabels = { local: 'Server', owncloud: 'ownCloud', smb: 'Share (SMB)' }

const copyFolders = (list) =>
  list.map((f) => ({ kind: f.kind, path: f.path, name: f.name ?? '', smb: f.smb ?? null, saved: { kind: f.kind, path: f.path, smb: f.smb ?? null } }))

function loadTab(which) {
  const s = settingsState
  if (which === 'uploads') form.uploads = copyFolders(s.uploads)
  if (which === 'archives') form.archives = s.archives.length ? copyFolders(s.archives) : [row('local')]
  if (which === 'connections') {
    form.owncloud.url = s.owncloud.url
    form.owncloud.username = s.owncloud.username
    form.owncloud.password = ''
    testResult.value = null
  }
}


function addFolder(which) {
  const list = form[which]
  if (list.length >= maxFolders) return
  const last = list[list.length - 1]?.kind ?? 'local'
  list.push(row(last))
}

// Upload folders can all go. The archive list always shows at least one
// row, so removing its last one leaves an empty row behind (which is
// skipped on save).
const isBlank = (r) => r.kind !== 'smb' && !r.path.trim()
const canRemove = (which) => which === 'uploads' || form[which].length > 1 || !isBlank(form[which][0])

// An inbox folder is removed at once (it was added at once, too), after
// asking; archive rows are edited in place and saved with Save.
async function removeFolder(which, i) {
  const list = form[which]
  if (which === 'uploads') {
    const r = list[i]
    const name = r.name || suggestedName(r) || r.path
    const ok = await confirmDialog({
      title: `Remove the inbox folder “${name}”?`,
      message: r.kind === 'smb'
        ? 'Its network share and login are deleted, so the scanner can no longer deliver to it. Documents from it that you chose not to file are deleted too.'
        : 'Docifier stops watching it. The folder and the files in it are left as they are.',
      confirmLabel: 'Remove folder',
      danger: true,
    })
    if (!ok) return
    list.splice(i, 1)
    await save('uploads')
    if (saveError.uploads) loadTab('uploads')
    return
  }
  if (list.length > 1) list.splice(i, 1)
  else if (!isBlank(list[0])) list.splice(0, 1, row('local'))
}

// The upload folders already listed, so the dialog doesn't add one twice.
const takenUploads = computed(() => form.uploads.filter((r) => r.kind !== 'smb').map((r) => `${r.kind}:${r.path.trim()}`))

function openAddUpload() {
  pendingConn.value = null
  addingUpload.value = true
}

function closeAddUpload() {
  addingUpload.value = false
  pendingConn.value = null
}

// Adding a folder in the dialog saves straight away: a new share only gets
// its login when saved, and a folder picked in a dialog is meant to be used.
// A connection entered in the dialog is saved with it.
async function addUpload(f) {
  if (form.uploads.length >= maxFolders) return
  form.uploads.push({ ...row(f.kind), path: f.path, name: f.name })
  addingUpload.value = false
  await save('uploads', pendingConn.value ? { owncloud: pendingConn.value } : {})
}

// --- archives ---
// Each archive is added with the dialog, renamed or removed in place, and
// every change is saved at once — like inbox folders.

const addingArchive = ref(false)
const takenArchives = computed(() => settingsState.archives.map((a) => `${a.kind}:${a.path}`))
const renaming = reactive({ index: -1, value: '' })
// How much of each archive is indexed, by name: { indexed, total }.
const archiveStats = ref({})

async function loadArchiveStats() {
  const list = settingsState.archives
  if (!list.length) return (archiveStats.value = {})
  try {
    if (list.length > 1) {
      // With several, the top of the archive tree lists the archives.
      // (An ownCloud archive has counts only once the archive was checked.)
      const res = await browseArchive('')
      const out = {}
      for (const e of res.entries ?? []) {
        if (e.isDir && e.index) out[e.name] = { indexed: e.indexedFiles ?? 0, total: e.totalFiles ?? 0 }
      }
      archiveStats.value = out
    } else {
      const s = statusState.index
      archiveStats.value = s ? { [list[0].name]: { indexed: s.scanned ? s.indexed : s.catalogCount ?? 0, total: s.scanned ? s.files : null } } : {}
    }
  } catch {
    archiveStats.value = {}
  }
}

function openAddArchive() {
  pendingConn.value = null
  addingArchive.value = true
}

async function addArchive(f) {
  if (settingsState.archives.length >= maxFolders) return
  form.archives = [...copyFolders(settingsState.archives), { ...row(f.kind), path: f.path, name: f.name }]
  addingArchive.value = false
  await save('archives', pendingConn.value ? { owncloud: pendingConn.value } : {})
  pendingConn.value = null
  if (saveError.archives) loadTab('archives')
  loadArchiveStats()
}

function startRename(i) {
  renaming.index = i
  renaming.value = settingsState.archives[i].name
}

async function commitRename(i) {
  const name = renaming.value.trim()
  if (!name || name === settingsState.archives[i].name) {
    renaming.index = -1
    return
  }
  form.archives = copyFolders(settingsState.archives)
  form.archives[i].name = name
  await save('archives')
  if (saveError.archives) loadTab('archives')
  else renaming.index = -1
  loadArchiveStats()
}

async function removeArchive(i) {
  const a = settingsState.archives[i]
  const ok = await confirmDialog({
    title: `Remove the archive “${a.name}”?`,
    message: 'Docifier stops using it: it is no longer suggested, and what was read from it is dropped from the index.',
    details: ['The folder and your documents in it are not touched.', 'You can add it again later; it is then read again.'],
    confirmLabel: 'Remove archive',
    danger: true,
  })
  if (!ok) return
  form.archives = copyFolders(settingsState.archives).filter((_, j) => j !== i)
  await save('archives')
  if (saveError.archives) loadTab('archives')
  loadArchiveStats()
}

watch(
  () => tab.value === 'archives' && settingsState.archives.length,
  (on) => on && loadArchiveStats(),
  { immediate: true },
)

function statsText(a) {
  const st = archiveStats.value[a.name]
  if (!st) return ''
  if (st.total === null || st.total === undefined) return `${st.indexed.toLocaleString()} documents indexed`
  if (!st.total) return 'No documents yet'
  if (st.indexed >= st.total) return `${st.total.toLocaleString()} documents, all indexed`
  return `${st.indexed.toLocaleString()} of ${st.total.toLocaleString()} documents indexed`
}

// What a folder will be called if its name is left empty: the last part of
// its path, or "Scanner" for an SMB folder.
function suggestedName(r) {
  if (r.kind === 'smb') return 'Scanner'
  const parts = r.path.replace(/\\/g, '/').split('/').filter(Boolean)
  return parts.length ? parts[parts.length - 1].replace(/^\.+/, '') || 'folder' : r.path.trim() === '/' ? 'folder' : ''
}

// The name field: with several folders, and always for an SMB folder (its
// share and login are named after it).
const showName = (which, r) => form[which].length > 1 || r.kind === 'smb'

// --- saving ---

// A row left empty is no folder yet and is skipped (so the connection can be
// saved on its own); the top of an ownCloud account is written "/". An SMB
// row is always a folder: a new one gets its login when saved.
// Archives always keep their name (even a single one is "Family" or
// "Work"); inbox folders only need one when there are several.
function folderPayload(list, { alwaysName = false } = {}) {
  const rows = list.filter((r) => r.kind === 'smb' || r.path.trim())
  return rows.map((r) => ({ kind: r.kind, path: r.path.trim(), name: alwaysName || rows.length > 1 || r.kind === 'smb' ? (r.name ?? '').trim() : '' }))
}

// Which tabs have changes that aren't saved yet.
const dirty = computed(() => ({
  connections:
    form.owncloud.url.trim() !== settingsState.owncloud.url ||
    form.owncloud.username.trim() !== settingsState.owncloud.username ||
    !!form.owncloud.password,
  uploads: JSON.stringify(folderPayload(form.uploads)) !== JSON.stringify(folderPayload(settingsState.uploads)),
  archives: JSON.stringify(folderPayload(form.archives, { alwaysName: true })) !== JSON.stringify(folderPayload(settingsState.archives, { alwaysName: true })),
}))
const anyDirty = computed(() => Object.values(dirty.value).some(Boolean))

async function showLogins(logins) {
  newLogins.value = [...newLogins.value.filter((l) => !logins.some((n) => n.share === l.share)), ...logins]
  await nextTick()
  loginsCard.value?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}

// Saves one tab; the others are sent as they were saved. `owncloud`
// overrides the connection sent (one entered in the add-upload dialog, or an
// empty one to remove it).
async function save(which, { owncloud } = {}) {
  saving.value = which
  saveError[which] = ''
  savedTab.value = ''
  const wasDirty = { ...dirty.value }
  const wasSetup = isWizard.value
  try {
    const { newSmbLogins, ...result } = await saveSettings({
      uploads: folderPayload(which === 'uploads' ? form.uploads : settingsState.uploads),
      archives: folderPayload(which === 'archives' ? form.archives : settingsState.archives, { alwaysName: true }),
      owncloud: owncloud ?? (which === 'connections' ? { ...form.owncloud } : savedConn.value),
    })
    applySettings(result)
    if (which === 'uploads') pendingConn.value = null
    // Show what was worked out (names, logins); tabs with unsaved edits keep them.
    for (const t of ['connections', 'uploads', 'archives']) {
      if (t === which || !wasDirty[t]) loadTab(t)
    }
    savedTab.value = which
    refreshStatus()
    if (newSmbLogins?.length) await showLogins(newSmbLogins)
    // The well-lit path: after the archive, on to the inbox folder.
    if (which === 'archives' && settingsState.archives.length && !settingsState.uploads.length) {
      toast('Archive saved — Docifier is reading it in the background. Next: where do new documents arrive?', { tone: 'success' })
      router.replace({ name: 'settings', params: { section: 'inbox' } })
    } else if (which === 'uploads' && wasSetup && settingsState.archives.length && settingsState.uploads.length) {
      toast("You're all set. New documents will appear in your Inbox.", { tone: 'success', action: { label: 'Go to Inbox', run: () => router.push('/') } })
    }
  } catch (e) {
    saveError[which] = e.message || 'Failed to save settings.'
  } finally {
    saving.value = ''
  }
}

// --- searchable PDFs ---

// Saved on its own, the moment it is switched: it has nothing to do with the
// folders, so unsaved folder edits stay as they are.
const savingTextLayer = ref(false)
const textLayerError = ref('')
async function setTextLayer(on) {
  savingTextLayer.value = true
  textLayerError.value = ''
  try {
    applySettings(await saveTextLayer(on))
    toast(on ? 'New scans will be made searchable.' : 'New scans will be left as they arrive.', { tone: 'success' })
  } catch (e) {
    textLayerError.value = e.message || 'Could not save the setting.'
  } finally {
    savingTextLayer.value = false
  }
}

async function newPassword(r) {
  const ok = await confirmDialog({
    title: `New password for “${r.name || r.path}”?`,
    message: "The current password stops working, so the scanner can't deliver to this folder until you enter the new one.",
    confirmLabel: 'Create new password',
  })
  if (!ok) return
  resetting.value = r.path
  saveError.uploads = ''
  try {
    await showLogins([await resetSmbPassword(r.path)])
  } catch (e) {
    saveError.uploads = e.message || 'Could not create a new password.'
  } finally {
    resetting.value = ''
  }
}

const canCopy = typeof navigator !== 'undefined' && !!navigator.clipboard && window.isSecureContext
async function copy(text, key) {
  try {
    await navigator.clipboard.writeText(text)
    copied.value = key
    setTimeout(() => {
      if (copied.value === key) copied.value = ''
    }, 1500)
  } catch {
    // Not allowed here; the value can still be selected by hand.
  }
}

// A "Saved" message belongs to the tab it was shown on.
watch(tab, () => (savedTab.value = ''))

onBeforeRouteLeave(async () => {
  if (!anyDirty.value) return true
  return confirmDialog({
    title: 'Leave without saving?',
    message: 'Some changes on this page are not saved yet.',
    confirmLabel: 'Leave without saving',
    cancelLabel: 'Stay',
  })
})

// App.vue only shows a page once the settings are loaded.
for (const t of ['connections', 'uploads', 'archives']) loadTab(t)

const tabs = computed(() => [
  { id: 'archives', label: 'Archives', list: 'archives', count: settingsState.archives.length, required: true },
  { id: 'inbox', label: 'Inbox folders', list: 'uploads', count: settingsState.uploads.length, required: true },
  { id: 'filenames', label: 'Filenames' },
  { id: 'owncloud', label: 'ownCloud', list: 'connections' },
  { id: 'statistics', label: 'Statistics' },
  { id: 'system', label: 'System' },
])

function engineText(e) {
  if (!e) return { cls: 'pill', text: 'Checking…' }
  if (e.ok) return { cls: 'pill pill-ok', text: 'Ready' }
  return { cls: 'pill pill-err', text: e.error || 'Not reachable' }
}

const folderSections = {
  inbox: {
    which: 'uploads',
    title: 'Inbox folders',
    one: 'inbox folder',
    local: ['/path/to/scanner/input', '/path/to/another/input'],
    cloud: ['Scans', 'Scans/Hall'],
  },
}
const sec = computed(() => folderSections[tab.value] ?? null)
</script>

<template>
  <div>
    <div class="page-header">
      <div>
        <h1>{{ isWizard ? 'Welcome to Docifier' : 'Settings' }}</h1>
        <p v-if="!isWizard">Your folders and connections. Changes apply right away.</p>
      </div>
    </div>

    <SetupChecklist v-if="isWizard" compact />

    <p v-if="settingsState.problem" class="alert alert-danger">
      <Icon name="alert" />
      <span class="alert-body"><strong>A folder can't be used right now.</strong> {{ settingsState.problem }}</span>
    </p>

    <p v-if="settingsState.warning && !isWizard" class="alert alert-warning" role="status">
      <Icon name="alert" /><span class="alert-body">{{ settingsState.warning }}</span>
    </p>

    <nav class="tabs" aria-label="Settings sections">
      <RouterLink
        v-for="t in tabs"
        :key="t.id"
        :to="{ name: 'settings', params: { section: t.id } }"
        replace
        class="tab"
        :class="{ active: tab === t.id }"
        :aria-current="tab === t.id ? 'page' : undefined"
      >
        {{ t.label }}
        <span v-if="t.required && !t.count" class="badge attention" title="Not set up yet">!</span>
        <span v-else-if="t.count" class="badge">{{ t.count }}</span>
        <span v-if="t.list && dirty[t.list]" class="unsaved" title="Unsaved changes" aria-label="Unsaved changes"></span>
      </RouterLink>
    </nav>

    <!-- Connections: the ownCloud account. -->
    <form v-if="tab === 'owncloud'" class="card panel" @submit.prevent="save('connections')">
      <div class="panel-head">
        <div>
          <h2>ownCloud</h2>
          <p class="intro">
            Only needed if your archive or an inbox folder is in ownCloud. Docifier reaches it over
            WebDAV with an app password.
          </p>
        </div>
        <span v-if="savedConnReady" class="pill pill-ok"><span class="dot" />Connected</span>
        <span v-else class="pill">Not connected</span>
      </div>

      <p v-if="ownCloudFolders.length" class="note">
        Used by
        <template v-for="(f, i) in ownCloudFolders" :key="i">
          {{ i ? ', ' : '' }}<strong>{{ f.name }}</strong> ({{ f.role }})</template>.
      </p>

      <div class="field">
        <label for="oc-url">WebDAV URL</label>
        <p class="hint">
          Typically <code>https://&lt;domain&gt;/remote.php/webdav</code>, where &lt;domain&gt; is
          the address you open ownCloud at (the newer
          <code>https://&lt;domain&gt;/remote.php/dav/files/&lt;username&gt;/</code> works too). In
          ownCloud's web interface, Files → Settings shows it. ownCloud folders are relative to it.
        </p>
        <input id="oc-url" v-model="form.owncloud.url" type="text" class="mono" placeholder="https://<domain>/remote.php/webdav" autocomplete="off" spellcheck="false" />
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
      <div class="test">
        <button type="button" class="btn btn-sm" :disabled="!connectionReady || testing" @click="testConnection">
          {{ testing ? 'Connecting…' : 'Test connection' }}
        </button>
        <span v-if="testResult" :class="testResult.ok ? 'success-text' : 'error-text'">{{ testResult.message }}</span>
      </div>

      <p v-if="saveError.connections" class="error-text">{{ saveError.connections }}</p>
      <p v-if="savedTab === 'connections'" class="success-text">Saved — changes are applied immediately.</p>

      <div class="panel-actions">
        <button
          v-if="settingsState.owncloud.url"
          type="button"
          class="btn btn-danger-ghost"
          :disabled="!!saving || ownCloudFolders.length > 0"
          :title="ownCloudFolders.length ? 'Remove the folders in ownCloud first' : ''"
          @click="removeConnection"
        >Remove connection</button>
        <button type="submit" class="btn btn-primary" :disabled="!!saving || !dirty.connections">
          {{ saving === 'connections' ? 'Checking and saving…' : 'Save' }}
        </button>
      </div>
    </form>

    <!-- Uploads and archives: a list of folders each. -->
    <!-- Archives: each one a named place where documents are filed. -->
    <template v-else-if="tab === 'archives'">
      <section class="card panel">
        <div class="panel-head">
          <div>
            <h2>Archives</h2>
            <p class="intro">
              Where your documents are filed, each sorted into its own subfolders — for example a family and a work
              archive. Docifier reads your archives to learn how you organize things, suggests the archive and folder
              for every new document, and files it there.
            </p>
          </div>
        </div>

        <ul v-if="settingsState.archives.length" class="archive-list">
          <li v-for="(a, i) in settingsState.archives" :key="a.kind + ':' + a.path" class="archive-item">
            <span class="archive-icon"><Icon :name="a.kind === 'owncloud' ? 'cloud' : 'archive'" :size="20" /></span>
            <div class="archive-main">
              <form v-if="renaming.index === i" class="rename" @submit.prevent="commitRename(i)" @keydown.esc="renaming.index = -1">
                <input
                  v-model="renaming.value"
                  type="text"
                  maxlength="64"
                  autocomplete="off"
                  spellcheck="false"
                  :aria-label="`New name for ${a.name}`"
                  autofocus
                />
                <button type="submit" class="btn btn-primary btn-sm" :disabled="!!saving || !renaming.value.trim()">Save</button>
                <button type="button" class="btn btn-sm" @click="renaming.index = -1">Cancel</button>
              </form>
              <strong v-else class="archive-name">{{ a.name }}</strong>
              <span class="archive-where">
                {{ a.kind === 'owncloud' ? 'In ownCloud' : 'On this server' }} · <span class="mono">{{ a.path }}</span>
              </span>
              <span v-if="statsText(a)" class="archive-stats">{{ statsText(a) }}</span>
            </div>
            <div v-if="renaming.index !== i" class="archive-actions">
              <button type="button" class="btn btn-ghost btn-sm" :disabled="!!saving" @click="startRename(i)">Rename</button>
              <button
                type="button"
                class="btn btn-ghost btn-sm btn-icon"
                :disabled="!!saving"
                :aria-label="`Remove ${a.name}`"
                title="Remove this archive"
                @click="removeArchive(i)"
              ><Icon name="trash" /></button>
            </div>
          </li>
        </ul>
        <div v-else class="archive-empty">
          <Icon name="archive" :size="28" />
          <strong>No archive yet</strong>
          <span>Add the folder where your documents are already filed.</span>
        </div>

        <div class="archive-add">
          <button
            type="button"
            class="btn"
            :class="{ 'btn-primary': !settingsState.archives.length }"
            :disabled="settingsState.archives.length >= maxFolders || !!saving"
            @click="openAddArchive"
          >
            <Icon name="plus" :size="14" /> {{ settingsState.archives.length ? 'Add another archive' : 'Add an archive' }}
          </button>
        </div>

        <p v-if="settingsState.archives.length > 1" class="note">
          With several archives, each suggestion names the archive too, like <em>{{ settingsState.archives[0].name }} › Finance</em>.
          Renaming an archive keeps everything filed, indexed and learned.
        </p>
        <p v-if="saveError.archives" class="error-text">{{ saveError.archives }}</p>
        <p v-if="saving === 'archives'" class="faint">Checking and saving…</p>
      </section>

      <IndexCard v-if="settingsState.archives.length" />

      <AddFolderDialog
        v-if="addingArchive"
        role="archive"
        :local-root="settingsState.localRoot"
        :connection="uploadConn"
        :connection-ready="uploadConnReady"
        :password-set="passwordSet"
        :taken="takenArchives"
        @connect="pendingConn = $event"
        @add="addArchive"
        @close="addingArchive = false; pendingConn = null"
      />
    </template>

    <template v-else-if="sec">
      <section v-if="sec.which === 'uploads' && newLogins.length" ref="loginsCard" class="card logins" role="status">
        <h2><Icon name="printer" /> Enter {{ newLogins.length === 1 ? 'this login' : 'these logins' }} in your scanner now</h2>
        <p class="hint">
          The password is shown only this once and is not stored anywhere. If you lose it, create a
          new one with <em>New password</em> next to the folder.
        </p>
        <div v-for="l in newLogins" :key="l.share" class="login">
          <h3>{{ l.folder }}</h3>
          <dl>
            <template v-for="f in [
              ['Server', l.server],
              ['Share', l.share],
              ['Path', l.path],
              ['Username', l.username],
              ['Password', l.password],
            ]" :key="f[0]">
              <dt>{{ f[0] }}</dt>
              <dd>
                <span class="mono selectable">{{ f[1] }}</span>
                <button v-if="canCopy" type="button" class="btn btn-sm copy" @click="copy(f[1], l.share + f[0])">
                  {{ copied === l.share + f[0] ? 'Copied' : 'Copy' }}
                </button>
              </dd>
            </template>
          </dl>
        </div>
        <p class="note">
          Scanners ask for this in different ways: either the path, or server and share separately.
          Leave the domain or workgroup empty (or <code>WORKGROUP</code>).
        </p>
        <div class="actions">
          <button type="button" class="btn btn-primary" @click="newLogins = []">Done, I've entered it</button>
        </div>
      </section>

      <form :key="sec.which" class="card panel" @submit.prevent="save(sec.which)">
        <div class="panel-head">
          <div>
            <h2>{{ sec.title }}</h2>
            <p v-if="sec.which === 'uploads'" class="intro">
              Where new documents arrive — the folder your scanner or phone saves to. Every new PDF
              in it shows up in your Inbox with a suggestion where to file it. A folder can be on this
              server, in your ownCloud<template v-if="settingsState.smbEnabled">, or a network share
              your scanner sends to directly</template>.
            </p>
            <p v-else class="intro">
              The folder where your documents are already filed, sorted into subfolders. Docifier reads
              it to learn how you organize things, and files accepted documents into it. It can be on
              this server or in your ownCloud and must already exist.
            </p>
          </div>
        </div>

        <div class="folders">
          <div v-for="(r, i) in form[sec.which]" :key="i" class="folder">
            <div class="folder-row">
              <input
                v-if="showName(sec.which, r)"
                v-model="r.name"
                type="text"
                class="name"
                :placeholder="suggestedName(r) || 'Name'"
                :aria-label="`Name of ${sec.one} ${i + 1}`"
                maxlength="64"
                autocomplete="off"
                spellcheck="false"
                title="What this folder is called. With several folders, each is shown under its name, like Family/Finance. An SMB share and its login are named after it."
              />
              <span class="kind-label">{{ kindLabels[r.kind] ?? r.kind }}</span>

              <template v-if="r.kind === 'smb'">
                <div class="smb-info">
                  <template v-if="r.smb">
                    <span class="mono selectable">{{ r.smb.path }}</span>
                    <span class="muted">login <span class="mono selectable">{{ r.smb.username }}</span></span>
                  </template>
                  <span v-else-if="r.path" class="muted">Login <span class="mono">{{ r.path }}</span></span>
                  <span v-else class="muted">A share and its own login are created when you save.</span>
                </div>
                <button
                  v-if="r.path && r.saved?.kind === 'smb' && r.saved?.path === r.path"
                  type="button"
                  class="btn btn-sm"
                  :disabled="resetting === r.path"
                  @click="newPassword(r)"
                >{{ resetting === r.path ? 'Creating…' : 'New password' }}</button>
              </template>
              <template v-else>
                <input
                  v-model="r.path"
                  type="text"
                  class="path mono"
                  :placeholder="(r.kind === 'owncloud' ? sec.cloud : sec.local)[Math.min(i, 1)]"
                  :aria-label="`${sec.one} ${i + 1}`"
                  autocomplete="off"
                  spellcheck="false"
                />
                <FolderPicker
                  v-model="r.path"
                  :kind="r.kind"
                  :owncloud="sec.which === 'uploads' ? uploadConn : savedConn"
                  :disabled="r.kind === 'owncloud' && !(sec.which === 'uploads' ? uploadConnReady : savedConnReady)"
                  disabled-reason="Connect your ownCloud first (Settings › ownCloud)"
                />
              </template>
              <button
                type="button"
                class="btn btn-sm remove"
                :disabled="!canRemove(sec.which)"
                :title="!canRemove(sec.which) ? 'Nothing to remove' : sec.which === 'uploads' ? 'Remove this folder' : 'Remove this folder (takes effect when you save)'"
                :aria-label="`Remove ${sec.one} ${i + 1}`"
                @click="removeFolder(sec.which, i)"
              ><Icon name="x" :size="14" /></button>
            </div>
            <p v-if="r.kind === 'smb' && r.smb && (r.smb.lastFile || r.smb.problem)" class="smb-status">
              <span v-if="r.smb.lastFile">Last file: {{ r.smb.lastFile }} ({{ r.smb.lastAt }})</span>
              <span v-if="r.smb.problem" class="error-text">{{ r.smb.problem }} ({{ r.smb.problemAt }})</span>
            </p>
          </div>

          <p v-if="form[sec.which].length === 0" class="empty">No {{ sec.one }} yet.</p>

          <button
            type="button"
            class="btn btn-sm add"
            :disabled="form[sec.which].length >= maxFolders || !!saving"
            @click="sec.which === 'uploads' ? openAddUpload() : addFolder(sec.which)"
          >
            <Icon name="plus" :size="14" /> Add {{ form[sec.which].length ? 'another' : 'an' }} {{ sec.one }}
          </button>
        </div>

        <div class="notes">
          <p v-if="form[sec.which].some((r) => r.kind === 'local') && settingsState.localRoot" class="note">
            Folders on this server must be inside <code>{{ settingsState.localRoot }}</code>.
          </p>
          <p v-if="form[sec.which].some((r) => r.kind === 'owncloud')" class="note">
            ownCloud folders are relative to the WebDAV URL under
            <RouterLink :to="{ name: 'settings', params: { section: 'owncloud' } }" replace>ownCloud</RouterLink>,
            like <code>{{ sec.cloud[0] }}</code> (<code>/</code> is the top of your account).
          </p>
          <p v-if="form.uploads.some((r) => r.kind === 'smb')" class="note">
              An SMB share has its own login, only for this folder: point your scanner at it (scan to SMB /
              network folder, as PDF) or give the login to whoever should send you documents. Each file is
              taken off the share a few seconds after it has been written and is then only kept here.
              Until then, anyone with the share's login can see, open or delete it, so give each sender
              a share of its own if they shouldn't see each other's documents. Removing a share deletes
              its login.
            </p>
            <p v-if="form.uploads.length > 1" class="note">
              With several inbox folders, each new file is shown under its folder's name, like
              <code>Hall/scan.pdf</code>.
            </p>
        </div>

        <p v-if="saveError[sec.which]" class="error-text">{{ saveError[sec.which] }}</p>
        <p v-if="savedTab === sec.which" class="success-text">Saved — changes are applied immediately.</p>

        <div v-if="dirty.uploads" class="panel-actions">
          <button type="submit" class="btn btn-primary" :disabled="!!saving || !dirty[sec.which]">
            {{ saving === sec.which ? 'Checking and saving…' : 'Save' }}
          </button>
        </div>
      </form>

      <section v-if="sec.which === 'uploads'" class="card panel">
        <div class="panel-head">
          <div>
            <h2>Searchable PDFs</h2>
            <p class="intro">
              A scan is usually just a picture of each page, with no text in it. Docifier reads the text anyway to
              suggest where a document goes. With this on, it also writes that text into the PDF as an invisible
              layer, so you can search the file and copy text out of it in any PDF viewer.
            </p>
          </div>
        </div>
        <div>
          <label class="toggle">
            <input
              type="checkbox"
              :checked="settingsState.textLayer"
              :disabled="savingTextLayer"
              @change="setTextLayer($event.target.checked)"
            />
            <span>Make new scans in my inbox searchable</span>
          </label>
          <p class="field-hint">
            Only documents that arrive from now on, and only pages without text of their own: PDFs that already have
            text are left as they are. The file in your inbox is replaced with the searchable version before it shows
            up for review. All pages are read, not just the first few, so long documents take longer.
          </p>
        </div>
        <p v-if="textLayerError" class="error-text">{{ textLayerError }}</p>
      </section>

      <AddFolderDialog
        v-if="addingUpload"
        :smb-enabled="settingsState.smbEnabled"
        :local-root="settingsState.localRoot"
        :connection="uploadConn"
        :connection-ready="uploadConnReady"
        :password-set="passwordSet"
        :taken="takenUploads"
        @connect="pendingConn = $event"
        @add="addUpload"
        @close="closeAddUpload"
      />
    </template>

    <!-- Filenames: whether and how suggested filenames are dated. -->
    <NamingSettings v-else-if="tab === 'filenames'" />

    <!-- Statistics: where processing time goes. -->
    <ProcessingStats v-else-if="tab === 'statistics'" />

    <!-- System: set by the administrator, the same for everyone. -->
    <section v-else-if="tab === 'system'" class="card panel">
      <div class="panel-head">
        <div>
          <h2>System</h2>
          <p class="intro">
            The engines that read your documents. They are shared by everyone on this server and set up by its
            administrator.
          </p>
        </div>
      </div>
      <dl class="dl">
        <dt>Language model server</dt>
        <dd><span :class="engineText(statusState.engines.ollama).cls">{{ engineText(statusState.engines.ollama).text }}</span> <span class="mono muted">{{ settingsState.models.ollamaHost }}</span></dd>
        <dt>Text recognition (OCR)</dt>
        <dd><span :class="engineText(statusState.engines.ocr).cls">{{ engineText(statusState.engines.ocr).text }}</span> <span class="mono muted">{{ settingsState.models.ocrHost }}</span></dd>
        <dt>Suggestion model</dt>
        <dd class="mono">{{ settingsState.models.visionModel }}</dd>
        <dt>Embedding model</dt>
        <dd class="mono">{{ settingsState.models.embedModel }}</dd>
        <dt>Scanner shares (SMB)</dt>
        <dd>{{ settingsState.smbEnabled ? 'Available for inbox folders' : 'Not enabled on this server' }}</dd>
      </dl>
    </section>
  </div>
</template>

<style scoped>
.toggle {
  display: inline-flex;
  align-items: center;
  gap: 0.55rem;
  font-size: 0.9rem;
  font-weight: 600;
  cursor: pointer;
}

.toggle input {
  width: 1rem;
  height: 1rem;
  margin: 0;
  accent-color: var(--accent);
  cursor: pointer;
}

.toggle:has(input:disabled) {
  cursor: progress;
}






/* --- tabs --- */

.tabs {
  display: flex;
  gap: 0.25rem;
  margin-bottom: 1rem;
  border-bottom: 1px solid var(--border);
  overflow-x: auto;
  scrollbar-width: none;
}

.tab {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 0.4rem;
  padding: 0.55rem 0.85rem;
  margin-bottom: -1px;
  border-bottom: 2px solid transparent;
  color: var(--text-muted);
  font-size: 0.9rem;
  font-weight: 560;
  text-decoration: none;
  white-space: nowrap;
  transition: color 0.12s ease, border-color 0.12s ease;
}

.tab:hover {
  color: var(--text);
}

.tab.active {
  color: var(--accent);
  border-bottom-color: var(--accent);
}

.badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 1.2rem;
  height: 1.2rem;
  padding: 0 0.3rem;
  border-radius: 999px;
  background: var(--surface-muted);
  color: var(--text-muted);
  font-size: 0.72rem;
  font-weight: 650;
}

.tab.active .badge {
  background: var(--accent-soft);
  color: var(--accent);
}

.badge.attention,
.tab.active .badge.attention {
  background: var(--warning-soft);
  color: var(--warning);
}

.unsaved {
  width: 0.45rem;
  height: 0.45rem;
  border-radius: 50%;
  background: var(--warning);
}

/* --- panels --- */

.panel {
  display: flex;
  flex-direction: column;
  gap: 1.1rem;
}


.panel-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 1rem;
}

.panel-head h2 {
  margin: 0 0 0.3rem;
  font-size: 1rem;
}



.panel-actions {
  display: flex;
  justify-content: flex-end;
  gap: 0.5rem;
  padding-top: 0.2rem;
}

.panel-actions .btn-danger-ghost {
  margin-right: auto;
}

.notes {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
}

.notes:not(:has(.note)) {
  display: none;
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

.intro {
  color: var(--text-muted);
  font-size: 0.88rem;
  margin: 0;
  max-width: 70ch;
}

.folder-row {
  display: flex;
  gap: 0.5rem;
  align-items: stretch;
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

.kind-label {
  flex: none;
  display: inline-flex;
  align-items: center;
  padding: 0 0.55rem;
  border-radius: var(--radius-sm);
  background: var(--surface-muted);
  color: var(--text-muted);
  font-size: 0.78rem;
  white-space: nowrap;
}

.empty {
  color: var(--text-faint);
  font-size: 0.85rem;
  margin: 0 0 0.5rem;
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
  .panel {
    padding: 1.1rem 1rem 1.2rem;
  }

  .panel-head {
    flex-direction: column;
    gap: 0.5rem;
  }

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



.note {
  color: var(--text-faint);
  font-size: 0.82rem;
  margin: 0;
}






.folder {
  margin-bottom: 0.5rem;
}

.smb-info {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.2rem 0.8rem;
  padding: 0.35rem 0.65rem;
  border: 1px dashed var(--border);
  border-radius: var(--radius-sm);
  font-size: 0.85rem;
}

.smb-status {
  display: flex;
  flex-wrap: wrap;
  gap: 0.2rem 1rem;
  margin: 0.3rem 0 0;
  font-size: 0.8rem;
  color: var(--text-muted);
}



.selectable {
  user-select: all;
  overflow-wrap: anywhere;
}

.logins {
  padding: 1.2rem 1.6rem;
  margin-bottom: 1rem;
  border-color: var(--accent);
  background: var(--accent-soft);
}

.logins h2 {
  font-size: 1rem;
  margin: 0 0 0.3rem;
}

.logins h3 {
  font-size: 0.92rem;
  margin: 0.9rem 0 0.2rem;
}

.logins dl {
  margin-top: 0.4rem;
}

.logins dd {
  display: flex;
  align-items: center;
  gap: 0.6rem;
}

.logins .actions {
  margin-top: 0.9rem;
}

.copy {
  flex: none;
}

/* --- archives --- */

.archive-list {
  list-style: none;
  margin: 0;
  padding: 0;
  border: 1px solid var(--border);
  border-radius: var(--radius);
}

.archive-item {
  display: flex;
  align-items: center;
  gap: 0.9rem;
  padding: 0.85rem 1rem;
}

.archive-item + .archive-item {
  border-top: 1px solid var(--border);
}

.archive-icon {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 2.4rem;
  height: 2.4rem;
  border-radius: var(--radius);
  background: var(--accent-soft);
  color: var(--accent);
}

.archive-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 0.1rem;
}

.archive-name {
  font-size: 0.98rem;
}

.archive-where {
  font-size: 0.8rem;
  color: var(--text-muted);
  overflow-wrap: anywhere;
}

.archive-stats {
  font-size: 0.78rem;
  color: var(--text-faint);
}

.archive-actions {
  flex: none;
  display: flex;
  gap: 0.2rem;
}

.rename {
  display: flex;
  gap: 0.4rem;
  max-width: 420px;
}

.archive-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 0.3rem;
  padding: 1.6rem;
  border: 1px dashed var(--border-strong);
  border-radius: var(--radius);
  color: var(--text-muted);
  font-size: 0.88rem;
  text-align: center;
}

.archive-empty .icon {
  color: var(--text-faint);
}

.archive-empty strong {
  color: var(--text);
}
</style>
