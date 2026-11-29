<script setup>
import { computed, nextTick, onMounted, ref } from 'vue'
import FolderBrowser from './FolderBrowser.vue'
import { browse } from '../api.js'

// Guides adding an inbox folder or an archive: first where it is (on the
// server, in ownCloud, or — inbox folders only — a new SMB share), then that
// kind's own step, then its name. An ownCloud folder needs a connection
// first; one entered here is handed back with "connect" so the page saves it
// with the folder.
const props = defineProps({
  // 'inbox': where new documents arrive; 'archive': where they are filed.
  role: { type: String, default: 'inbox' },
  smbEnabled: { type: Boolean, default: false },
  localRoot: { type: String, default: '' },
  // The ownCloud connection in the form and whether it can be used as is.
  connection: { type: Object, required: true },
  connectionReady: { type: Boolean, default: false },
  passwordSet: { type: Boolean, default: false },
  // "kind:path" of the folders of this role already listed.
  taken: { type: Array, default: () => [] },
})
const emit = defineEmits(['add', 'connect', 'close'])

// choose | local | connect | owncloud | smb
const step = ref('choose')
const path = ref(null)
const name = ref('')

const conn = ref({ url: '', username: '', password: '' })
const connecting = ref(false)
const connectError = ref('')
const dialog = ref(null)

const isArchive = computed(() => props.role === 'archive')

const kinds = computed(() => {
  if (isArchive.value) {
    return [
      {
        value: 'local',
        title: 'Archive on this server',
        text: 'Your filed documents are in a folder on the Docifier server (or a drive mounted there).',
      },
      {
        value: 'owncloud',
        title: 'Archive in ownCloud',
        text: props.connectionReady
          ? 'Your filed documents are in a folder of your ownCloud.'
          : 'Your filed documents are in a folder of your ownCloud. You connect your ownCloud account first.',
      },
    ]
  }
  const list = [
    {
      value: 'local',
      title: 'Folder on this server',
      text: props.localRoot
        ? 'Pick or create a folder in your own folder on the Docifier server.'
        : 'Pick or create a folder on the Docifier server.',
    },
    {
      value: 'owncloud',
      title: 'Folder in ownCloud',
      text: props.connectionReady
        ? 'Pick or create a folder in your ownCloud, for example the one your phone uploads scans to.'
        : 'Pick or create a folder in your ownCloud. You connect your ownCloud account first.',
    },
  ]
  if (props.smbEnabled) {
    list.push({
      value: 'smb',
      title: 'New network share (SMB)',
      text: 'Create a share with its own login that a scanner, or anyone you give the login to, can send documents to.',
    })
  }
  return list
})

const lastPart = (p) => (p ?? '').replace(/\\/g, '/').split('/').filter(Boolean).pop() ?? ''
const alreadyListed = computed(() => path.value !== null && props.taken.includes(`${step.value}:${path.value}`))

function pick(kind) {
  path.value = null
  name.value = ''
  if (kind === 'owncloud' && !props.connectionReady) {
    conn.value = { url: props.connection.url, username: props.connection.username, password: props.connection.password }
    connectError.value = ''
    step.value = 'connect'
  } else {
    step.value = kind
  }
}

function changeConnection() {
  conn.value = { url: props.connection.url, username: props.connection.username, password: '' }
  connectError.value = ''
  step.value = 'connect'
}

// Trying the top folder checks the connection; a blank password uses the
// saved one if the URL and username are the saved ones.
async function connect() {
  connecting.value = true
  connectError.value = ''
  const c = { url: conn.value.url.trim(), username: conn.value.username.trim(), password: conn.value.password }
  try {
    await browse({ kind: 'owncloud', path: '', owncloud: c })
    emit('connect', c)
    path.value = null
    step.value = 'owncloud'
  } catch (e) {
    connectError.value = e.message || 'Could not connect.'
  } finally {
    connecting.value = false
  }
}

function add() {
  if (step.value === 'smb') {
    emit('add', { kind: 'smb', path: '', name: name.value.trim() || 'Scanner' })
  } else if (path.value !== null && !alreadyListed.value) {
    emit('add', { kind: step.value, path: path.value, name: name.value.trim() })
  }
}

onMounted(async () => {
  await nextTick()
  dialog.value?.focus()
})
</script>

<template>
  <Teleport to="body">
    <div class="overlay" @click.self="emit('close')">
      <div
        ref="dialog"
        class="modal card"
        role="dialog"
        aria-modal="true"
        aria-labelledby="add-upload-title"
        tabindex="-1"
        @keydown.esc="emit('close')"
      >
        <div class="modal-header">
          <strong id="add-upload-title">
            <template v-if="step === 'choose'">{{ isArchive ? 'Add an archive' : 'Add an inbox folder' }}</template>
            <template v-else-if="step === 'local'">{{ isArchive ? 'Archive on this server' : 'Folder on this server' }}</template>
            <template v-else-if="step === 'connect'">Connect your ownCloud</template>
            <template v-else-if="step === 'owncloud'">{{ isArchive ? 'Archive in ownCloud' : 'Folder in ownCloud' }}</template>
            <template v-else>New network share</template>
          </strong>
          <button type="button" class="btn btn-sm" @click="emit('close')">Cancel</button>
        </div>

        <!-- Where the new folder is. -->
        <template v-if="step === 'choose'">
          <p class="hint">
            <template v-if="isArchive">
              An archive is a folder with documents you have already filed, sorted into subfolders — for example
              a family and a work archive. Where is this one?
            </template>
            <template v-else>Where should Docifier watch for new documents?</template>
          </p>
          <div class="choices">
            <button v-for="k in kinds" :key="k.value" type="button" class="choice" @click="pick(k.value)">
              <strong>{{ k.title }}</strong>
              <span>{{ k.text }}</span>
            </button>
          </div>
        </template>

        <!-- A folder on the server. -->
        <template v-else-if="step === 'local'">
          <p class="hint">
            <template v-if="isArchive">Open the top folder of this archive — the one that holds its subfolders.</template>
            <template v-else>Open the folder new documents should go to, or create one with <em>New folder</em>.</template>
            <template v-if="localRoot">
              Folders on this server must be inside your folder <code>{{ localRoot }}</code>; with the
              Docker setup that is <code>data/&lt;your username&gt;</code> in Docifier's storage folder.
            </template>
          </p>
          <FolderBrowser kind="local" :start="localRoot" @update:path="path = $event" />
        </template>

        <!-- The ownCloud connection, if it isn't set up yet. -->
        <form v-else-if="step === 'connect'" class="connect" @submit.prevent="connect">
          <p class="hint">
            Docifier reaches your ownCloud over WebDAV. The WebDAV URL is typically
            <code>https://&lt;domain&gt;/remote.php/webdav</code>, where &lt;domain&gt; is the address
            you open ownCloud at; in ownCloud's web interface, Files → Settings shows it. Create an app password under Settings → Security → App passwords, so
            you don't hand over your real password. It is stored encrypted.
          </p>
          <label>
            WebDAV URL
            <input v-model="conn.url" type="text" placeholder="https://<domain>/remote.php/webdav" autocomplete="off" spellcheck="false" />
          </label>
          <label>
            ownCloud username
            <input v-model="conn.username" type="text" autocomplete="off" spellcheck="false" />
          </label>
          <label>
            App password
            <input
              v-model="conn.password"
              type="password"
              :placeholder="passwordSet ? '•••••••• (saved)' : ''"
              autocomplete="new-password"
            />
          </label>
          <p v-if="connectError" class="error-text">{{ connectError }}</p>
        </form>

        <!-- A folder in ownCloud. -->
        <template v-else-if="step === 'owncloud'">
          <p class="hint">
            <template v-if="isArchive">Open the top folder of this archive — the one that holds its subfolders.</template>
            <template v-else>Open the folder new documents should go to, or create one with <em>New folder</em>.</template>
            Connected as <strong>{{ connection.username }}</strong>
            (<button type="button" class="link" @click="changeConnection">change</button>).
          </p>
          <FolderBrowser kind="owncloud" :owncloud="connection" @update:path="path = $event" />
        </template>

        <!-- A new SMB share. -->
        <template v-else>
          <p class="hint">
            Docifier creates a network share (SMB) with its own login, only for this folder. Give its
            address and login to whatever or whoever should send you documents: your scanner
            (<em>scan to network folder</em>, as PDF), a colleague, or your own computer. Everything
            dropped there lands in your Inbox.
          </p>
          <p class="hint">
            Each file is taken off the share a few seconds after it has been written and is then
            only kept in Docifier. Until then, anyone with the login can see, open or delete it, so
            give each sender (or scanner) a share of its own if they shouldn't see each other's
            documents.
          </p>
        </template>

        <!-- The name, for every kind of folder. -->
        <label v-if="step === 'local' || step === 'owncloud' || step === 'smb'" class="name">
          {{ step === 'smb' ? 'Name of the share' : isArchive ? 'Name of the archive' : 'Name (optional)' }}
          <input
            v-model="name"
            type="text"
            :placeholder="step === 'smb' ? 'Scanner' : lastPart(path) || 'Name'"
            maxlength="64"
            autocomplete="off"
            spellcheck="false"
          />
          <span class="note">
            <template v-if="step === 'smb'">The share and its login are named after it.</template>
            <template v-else-if="isArchive">How this archive is called everywhere in Docifier, for example “Family” or “Work”. You can rename it later.</template>
            <template v-else>With several inbox folders, each is shown under its name.</template>
          </span>
        </label>

        <p v-if="alreadyListed" class="error-text">This folder is already one of your {{ isArchive ? 'archives' : 'inbox folders' }}.</p>
        <p v-if="step === 'smb'" class="note">
          Creating the share saves your settings; its login is shown once afterwards.
        </p>

        <div v-if="step !== 'choose'" class="modal-actions">
          <button type="button" class="btn back" @click="step = 'choose'">Back</button>
          <button v-if="step === 'connect'" type="button" class="btn btn-primary" :disabled="connecting || !conn.url.trim() || !conn.username.trim()" @click="connect">
            {{ connecting ? 'Connecting…' : 'Connect' }}
          </button>
          <button v-else-if="step === 'smb'" type="button" class="btn btn-primary" @click="add">Create share</button>
          <button v-else type="button" class="btn btn-primary" :disabled="path === null || alreadyListed" @click="add">
            {{ isArchive ? 'Add archive' : 'Use this folder' }}
          </button>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.overlay {
  position: fixed;
  inset: 0;
  background: rgba(10, 12, 16, 0.5);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 100;
  padding: 1.5rem;
}

.modal {
  width: min(540px, 100%);
  max-height: 90vh;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 0.7rem;
  padding: 1.1rem 1.2rem;
}

.modal:focus {
  outline: none;
}

.modal-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 0 0.7rem;
}

.hint {
  color: var(--text-muted);
  font-size: 0.85rem;
  margin: 0;
}

.note {
  color: var(--text-faint);
  font-size: 0.8rem;
  margin: 0;
  font-weight: normal;
}

.choices {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
}

.choice {
  display: flex;
  flex-direction: column;
  gap: 0.2rem;
  text-align: left;
  padding: 0.75rem 0.9rem;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface);
  color: var(--text);
  cursor: pointer;
  font: inherit;
}

.choice:hover,
.choice:focus-visible {
  border-color: var(--accent);
  background: var(--accent-soft);
  outline: none;
}

.choice strong {
  font-size: 0.92rem;
}

.choice span {
  color: var(--text-muted);
  font-size: 0.83rem;
}

.connect {
  display: flex;
  flex-direction: column;
  gap: 0.7rem;
}

label {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  font-size: 0.85rem;
  font-weight: 650;
  color: var(--text);
}

input {
  width: 100%;
  padding: 0.5rem 0.65rem;
  border-radius: var(--radius-sm);
  border: 1px solid var(--border);
  background: var(--surface);
  color: var(--text);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 0.85rem;
  font-weight: normal;
}

input:focus {
  outline: none;
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft);
}

.link {
  border: none;
  background: none;
  padding: 0;
  color: var(--accent);
  cursor: pointer;
  font: inherit;
  text-decoration: underline;
}

.error-text {
  color: var(--danger);
  font-size: 0.85rem;
  margin: 0;
}

.modal-actions {
  margin-top: 0.3rem;
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
}

.modal-actions .back {
  margin-right: auto;
}
</style>
