<script setup>
// A dialog to choose a folder in the archive: first the archive folder (when
// there are several), then a folder inside it, one level at a time.
import { computed, onMounted, onUnmounted, ref } from 'vue'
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

async function go(p) {
  loading.value = true
  error.value = ''
  try {
    current.value = await browseArchive(p, { stats: false })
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

onMounted(async () => {
  let p = props.start.trim().replace(/^\/+|\/+$/g, '')
  if (p === '.') p = ''
  if (several && !splitArchivePath(p).archive) p = ''
  // Walk up to the nearest folder that exists.
  for (;;) {
    await go(p)
    if (!error.value || !p) break
    p = parentOf(p)
  }
})

function onKeydown(e) {
  if (e.key === 'Escape') emit('close')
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

        <nav class="crumbs" aria-label="Folder">
          <template v-for="(c, i) in crumbs" :key="c.path">
            <button type="button" class="crumb" :disabled="i === crumbs.length - 1" @click="go(c.path)">{{ c.name }}</button>
            <span v-if="i < crumbs.length - 1" class="sep">/</span>
          </template>
        </nav>

        <p v-if="error" class="error-text">{{ error }}</p>

        <div class="list" :class="{ loading }">
          <button v-if="path" type="button" class="row up" @click="go(parentOf(path))">
            <Icon class="kind" name="up" /><span>Up one level</span>
          </button>
          <button v-for="f in folders" :key="f.path" type="button" class="row" @click="go(f.path)">
            <Icon class="kind" :name="atArchives ? 'archive' : 'folder'" />
            <span class="name">{{ f.name }}</span>
            <Icon class="chev" name="chevron" :size="14" />
          </button>
          <p v-if="!loading && current && !folders.length" class="empty">No subfolders here.</p>
        </div>

        <div class="foot">
          <span class="chosen">
            <template v-if="atArchives">Open one of your archives first.</template>
            <template v-else>File into <ArchivePath :path="path" /></template>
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

.crumbs {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.15rem;
  font-size: 0.85rem;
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
