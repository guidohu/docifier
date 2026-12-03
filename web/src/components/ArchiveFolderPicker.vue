<script setup>
// A dialog to choose a folder in the archive: first the archive folder (when
// there are several), then a folder inside it, one level at a time.
//
// "New folder" adds a folder only here, not in the archive: filing creates
// the destination folder anyway, so a folder made and then not used leaves
// nothing behind. Folders made like this can be opened, nested and left
// again while the dialog is open.
import { computed, nextTick, onMounted, onUnmounted, ref } from 'vue'
import { browseArchive } from '../api.js'
import { hasSeveralArchives, splitArchivePath } from '../archivePath.js'
import ArchivePath from './ArchivePath.vue'
import { settingsState } from '../settingsStore.js'
import Icon from './Icon.vue'

const props = defineProps({
  // Where to start; when it doesn't exist (yet), its nearest parent that does.
  start: { type: String, default: '' },
})
const emit = defineEmits(['select', 'close'])

const several = hasSeveralArchives()
const current = ref(null) // { path, entries }
const loading = ref(false)
const error = ref('')

const folders = computed(() => (current.value?.entries ?? []).filter((e) => e.isDir))
const path = computed(() => current.value?.path ?? '')
// With several archives the top level only holds the archive folders
// themselves; a document has to go inside one of them.
const atArchives = computed(() => several && path.value === '')

const crumbs = computed(() => {
  const out = [{ name: several ? 'All archives' : settingsState.archives[0]?.name || 'Archive', path: '' }]
  let acc = ''
  for (const part of path.value.split('/').filter(Boolean)) {
    acc = acc ? `${acc}/${part}` : part
    out.push({ name: part, path: acc })
  }
  return out
})

// Folders made with "New folder" that don't exist in the archive (yet).
const made = ref([])
const isNew = computed(() => made.value.includes(path.value))

function madeIn(p) {
  return made.value
    .filter((m) => parentOf(m) === p)
    .map((m) => ({ name: m.slice(m.lastIndexOf('/') + 1), path: m, isDir: true, isNew: true }))
}

async function go(p) {
  creating.value = false
  error.value = ''
  if (made.value.includes(p)) {
    current.value = { path: p, entries: madeIn(p) }
    return
  }
  loading.value = true
  try {
    const res = await browseArchive(p, { stats: false })
    const names = new Set((res.entries ?? []).map((e) => e.name.toLowerCase()))
    res.entries = [...(res.entries ?? []), ...madeIn(res.path ?? p).filter((e) => !names.has(e.name.toLowerCase()))]
    res.entries.sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: 'base', numeric: true }))
    current.value = res
  } catch (e) {
    error.value = e.message || 'Could not list the folder.'
  } finally {
    loading.value = false
  }
}

function parentOf(p) {
  const i = p.lastIndexOf('/')
  return i < 0 ? '' : p.slice(0, i)
}

// --- New folder ---

const creating = ref(false)
const newName = ref('')
const createError = ref('')
const nameInput = ref(null)

async function startCreating() {
  creating.value = true
  newName.value = ''
  createError.value = ''
  await nextTick()
  nameInput.value?.focus()
}

function create() {
  const name = newName.value.trim()
  if (!name) return
  if (name === '.' || name === '..' || /[/\\\0]/.test(name) || name.startsWith('.')) {
    createError.value = "Enter a folder name without slashes that doesn't start with a dot."
    return
  }
  const taken = folders.value.find((f) => f.name.toLowerCase() === name.toLowerCase())
  if (taken) {
    createError.value = `A folder called “${taken.name}” already exists here.`
    return
  }
  const p = path.value ? `${path.value}/${name}` : name
  made.value = [...made.value, p]
  go(p)
}

onMounted(async () => {
  let p = props.start.trim().replace(/^\/+|\/+$/g, '')
  if (p === '.') p = ''
  if (several && !splitArchivePath(p).archive) p = ''
  // Walk up to the nearest folder that exists.
  const wanted = p
  for (;;) {
    await go(p)
    if (!error.value || !p) break
    p = parentOf(p)
  }
  // The folders below it are new (a suggestion, or typed in): show them as
  // made here, and open the one asked for. Not when even the archive itself
  // was not found.
  if (!error.value && p !== wanted && !(several && p === '')) {
    const missing = []
    for (let m = wanted; m !== p; m = parentOf(m)) missing.unshift(m)
    made.value = [...made.value, ...missing]
    await go(wanted)
  }
})

function onKeydown(e) {
  if (e.key !== 'Escape') return
  if (creating.value) creating.value = false
  else emit('close')
}
window.addEventListener('keydown', onKeydown)
onUnmounted(() => window.removeEventListener('keydown', onKeydown))
</script>

<template>
  <Teleport to="body">
    <div class="overlay" @click.self="emit('close')">
      <div class="picker card" role="dialog" aria-modal="true" aria-label="Choose a folder in the archive">
        <div class="head">
          <strong>Choose a folder</strong>
          <button type="button" class="btn btn-sm" @click="emit('close')">Close</button>
        </div>

        <div class="path-bar">
          <nav class="crumbs" aria-label="Folder">
            <template v-for="(c, i) in crumbs" :key="c.path">
              <button type="button" class="crumb" :disabled="i === crumbs.length - 1" @click="go(c.path)">{{ c.name }}</button>
              <span v-if="i < crumbs.length - 1" class="sep">/</span>
            </template>
          </nav>
          <button
            v-if="!creating && !atArchives && current"
            type="button"
            class="btn btn-sm"
            :disabled="loading"
            @click="startCreating"
          >
            <Icon name="plus" :size="14" /> New folder
          </button>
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
            @input="createError = ''"
          />
          <button type="submit" class="btn btn-sm btn-primary" :disabled="!newName.trim()">Create</button>
          <button type="button" class="btn btn-sm" @click="creating = false">Cancel</button>
        </form>
        <p v-if="creating && createError" class="error-text">{{ createError }}</p>

        <p v-if="error" class="error-text">{{ error }}</p>

        <div class="list" :class="{ loading }">
          <button v-if="path" type="button" class="row up" @click="go(parentOf(path))">
            <Icon class="kind" name="up" /><span>Up one level</span>
          </button>
          <button v-for="f in folders" :key="f.path" type="button" class="row" @click="go(f.path)">
            <Icon class="kind" :name="atArchives ? 'archive' : 'folder'" />
            <span class="name">{{ f.name }}</span>
            <span v-if="f.isNew" class="badge">new</span>
            <Icon class="chev" name="chevron" :size="14" />
          </button>
          <p v-if="isNew && !folders.length" class="empty">
            New folder — it is created in the archive when you file the document.
          </p>
          <p v-else-if="!loading && current && !folders.length" class="empty">No subfolders here.</p>
        </div>

        <div class="foot">
          <span class="chosen">
            <template v-if="atArchives">Open one of your archives first.</template>
            <template v-else>File into <ArchivePath :path="path" /><span v-if="isNew" class="badge">new</span></template>
          </span>
          <button type="button" class="btn btn-primary" :disabled="atArchives || loading || !current" @click="emit('select', path)">
            Choose this folder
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
  background: rgba(0, 0, 0, 0.45);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 100;
  padding: 1rem;
}

.picker {
  width: min(560px, 100%);
  max-height: min(80vh, 100%);
  display: flex;
  flex-direction: column;
  gap: 0.7rem;
  padding: 1rem;
  cursor: auto;
}

.head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.8rem;
}

.path-bar {
  display: flex;
  align-items: center;
  gap: 0.5rem;
}

.path-bar .btn {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 0.3rem;
}

.crumbs {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.15rem;
  font-size: 0.85rem;
}

.create {
  display: flex;
  gap: 0.4rem;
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

.badge {
  flex: none;
  margin-left: 0.35rem;
  padding: 0.05rem 0.4rem;
  border-radius: 999px;
  background: var(--accent-soft);
  color: var(--accent);
  font-size: 0.72rem;
  font-weight: 600;
}

.crumb {
  border: none;
  background: none;
  padding: 0.1rem 0.2rem;
  color: var(--accent);
  font: inherit;
  cursor: pointer;
}

.crumb:disabled {
  color: var(--text);
  font-weight: 650;
  cursor: default;
}

.sep {
  color: var(--text-faint);
}

.list {
  flex: 1;
  min-height: 8rem;
  overflow-y: auto;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  padding: 0.25rem;
  transition: opacity 0.12s ease;
}

.list.loading {
  opacity: 0.5;
}

.row {
  display: flex;
  align-items: center;
  gap: 0.55rem;
  width: 100%;
  padding: 0.45rem 0.6rem;
  border: none;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--text);
  font-size: 0.88rem;
  text-align: left;
  cursor: pointer;
}

.row:hover {
  background: var(--surface-muted);
}

.row.up {
  color: var(--text-muted);
}

.kind {
  color: var(--accent);
}

.row.up .kind {
  color: var(--text-muted);
}

.name {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}

.chev {
  color: var(--text-faint);
}

.empty {
  margin: 0;
  padding: 0.7rem 0.6rem;
  color: var(--text-faint);
  font-size: 0.85rem;
}

.foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 0.6rem;
}

.chosen {
  min-width: 0;
  font-size: 0.85rem;
  color: var(--text-muted);
}

.error-text {
  margin: 0;
  color: var(--danger);
  font-size: 0.85rem;
}
</style>
