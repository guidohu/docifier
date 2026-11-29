<script setup>
import { nextTick, onMounted, ref } from 'vue'
import { browse, makeFolder } from '../api.js'

// Browses the folders on the server or in ownCloud one level at a time and
// can create new ones. The folder being looked at is the one chosen: it is
// reported with update:path whenever it changes.
const props = defineProps({
  // "local": a folder on the server (absolute path); "owncloud": a folder in
  // ownCloud (path relative to the WebDAV URL), reached with `owncloud`, the
  // connection typed into the form (it may not be saved yet).
  kind: { type: String, default: 'local' },
  owncloud: { type: Object, default: () => ({}) },
  // Where to start; if it can't be listed (it may not exist yet), the top.
  start: { type: String, default: '' },
})
const emit = defineEmits(['update:path'])

const loading = ref(false)
const error = ref('')
const current = ref(null) // { path, parent, entries }

const creating = ref(false)
const newName = ref('')
const createError = ref('')
const busy = ref(false)
const nameInput = ref(null)

async function go(path, { fallback = false } = {}) {
  loading.value = true
  error.value = ''
  try {
    current.value = await browse({ kind: props.kind, path, owncloud: props.owncloud })
    emit('update:path', current.value.path)
  } catch (e) {
    if (fallback && path) return go('')
    error.value = e.message || 'Failed to browse.'
  } finally {
    loading.value = false
  }
}

async function startCreating() {
  creating.value = true
  newName.value = ''
  createError.value = ''
  await nextTick()
  nameInput.value?.focus()
}

async function create() {
  const name = newName.value.trim()
  if (!name || !current.value) return
  busy.value = true
  createError.value = ''
  try {
    const { path } = await makeFolder({ kind: props.kind, path: current.value.path, name, owncloud: props.owncloud })
    creating.value = false
    await go(path)
  } catch (e) {
    createError.value = e.message || 'Could not create the folder.'
  } finally {
    busy.value = false
  }
}

onMounted(() => go(props.start || '', { fallback: true }))
</script>

<template>
  <div class="browser">
    <p v-if="error" class="error-text">{{ error }}</p>

    <div v-if="current" class="path-bar">
      <span class="mono path">{{ kind === 'owncloud' ? 'ownCloud: /' + current.path : current.path }}</span>
      <button v-if="!creating" type="button" class="btn btn-sm" @click="startCreating">New folder</button>
    </div>

    <form v-if="creating" class="create" @submit.prevent="create">
      <input
        ref="nameInput"
        v-model="newName"
        type="text"
        placeholder="Name of the new folder"
        aria-label="Name of the new folder"
        maxlength="128"
        autocomplete="off"
        spellcheck="false"
        @keydown.esc.stop="creating = false"
      />
      <button type="submit" class="btn btn-sm btn-primary" :disabled="busy || !newName.trim()">
        {{ busy ? 'Creating…' : 'Create' }}
      </button>
      <button type="button" class="btn btn-sm" @click="creating = false">Cancel</button>
    </form>
    <p v-if="creating && createError" class="error-text">{{ createError }}</p>

    <div class="entries">
      <button
        v-if="current && (current.parent || (kind === 'owncloud' && current.path))"
        type="button"
        class="entry parent"
        @click="go(current.parent ?? '')"
      >.. (up)</button>
      <button v-for="e in current?.entries ?? []" :key="e.path" type="button" class="entry" @click="go(e.path)">
        {{ e.name }}
      </button>
      <p v-if="current && (current.entries ?? []).length === 0" class="empty-note">No subfolders here.</p>
      <p v-if="loading" class="empty-note">Loading…</p>
    </div>
  </div>
</template>

<style scoped>
.browser {
  display: flex;
  flex-direction: column;
  min-height: 0;
  flex: 1;
}

.path-bar {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  font-size: 0.8rem;
  color: var(--text-muted);
  background: var(--surface-muted);
  border-radius: var(--radius-sm);
  padding: 0.3rem 0.3rem 0.3rem 0.6rem;
  margin-bottom: 0.6rem;
}

.path-bar .path {
  flex: 1;
  min-width: 0;
  word-break: break-all;
}

.path-bar .btn {
  flex: none;
}

.create {
  display: flex;
  gap: 0.4rem;
  margin-bottom: 0.6rem;
}

.create input {
  flex: 1;
  min-width: 0;
  padding: 0.4rem 0.6rem;
  border-radius: var(--radius-sm);
  border: 1px solid var(--border);
  background: var(--surface);
  color: var(--text);
  font-size: 0.85rem;
}

.create input:focus {
  outline: none;
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft);
}

.entries {
  flex: 1;
  overflow-y: auto;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  min-height: 160px;
  max-height: 40vh;
}

.entry {
  display: block;
  width: 100%;
  text-align: left;
  padding: 0.5rem 0.7rem;
  border: none;
  background: none;
  color: var(--text);
  cursor: pointer;
  font-size: 0.88rem;
  border-bottom: 1px solid var(--border);
}

.entry:last-child {
  border-bottom: none;
}

.entry:hover {
  background: var(--surface-muted);
}

.entry.parent {
  color: var(--text-muted);
}

.empty-note {
  padding: 0.6rem 0.7rem;
  color: var(--text-faint);
  font-size: 0.85rem;
  margin: 0;
}

.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}

.error-text {
  color: var(--danger);
  font-size: 0.85rem;
  margin: 0 0 0.6rem;
}
</style>
