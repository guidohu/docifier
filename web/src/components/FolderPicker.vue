<script setup>
import { ref } from 'vue'
import { browse } from '../api.js'

const props = defineProps({
  modelValue: { type: String, default: '' },
  // "local": a folder on the server (absolute path); "owncloud": a folder in
  // ownCloud (path relative to the WebDAV URL), reached with `owncloud`, the
  // connection typed into the form (it may not be saved yet).
  kind: { type: String, default: 'local' },
  owncloud: { type: Object, default: () => ({}) },
  disabled: { type: Boolean, default: false },
  disabledReason: { type: String, default: '' },
})
const emit = defineEmits(['update:modelValue'])

const open = ref(false)
const loading = ref(false)
const error = ref('')
const current = ref(null) // { path, parent, entries }

async function go(path) {
  loading.value = true
  error.value = ''
  try {
    current.value = await browse({ kind: props.kind, path, owncloud: props.owncloud })
  } catch (e) {
    error.value = e.message || 'Failed to browse.'
  } finally {
    loading.value = false
  }
}

function openPicker() {
  open.value = true
  go(props.modelValue || '')
}

function choose() {
  if (current.value) emit('update:modelValue', current.value.path)
  open.value = false
}
</script>

<template>
  <button type="button" class="btn btn-sm" :disabled="disabled" :title="disabled ? disabledReason : ''" @click="openPicker">Browse…</button>

  <Teleport to="body">
    <div v-if="open" class="overlay" @click.self="open = false">
      <div class="modal card">
        <div class="modal-header">
          <strong>Choose a folder</strong>
          <button type="button" class="btn btn-sm" @click="open = false">Close</button>
        </div>

        <p v-if="error" class="error-text">{{ error }}</p>

        <div v-if="current" class="path-bar mono">{{ kind === 'owncloud' ? 'ownCloud: /' + current.path : current.path }}</div>

        <div class="entries">
          <button
            v-if="current && (current.parent || (kind === 'owncloud' && current.path))"
            type="button"
            class="entry parent"
            @click="go(current.parent ?? '')"
          >.. (up)</button>
          <button
            v-for="e in current?.entries ?? []"
            :key="e.path"
            type="button"
            class="entry"
            @click="go(e.path)"
          >{{ e.name }}</button>
          <p v-if="current && (current.entries ?? []).length === 0" class="empty-note">
            No subfolders here.
          </p>
        </div>

        <div v-if="loading" class="loading-note">Loading…</div>

        <div class="modal-actions">
          <button type="button" class="btn btn-primary" :disabled="!current" @click="choose">
            Use this folder
          </button>
          <button type="button" class="btn" @click="open = false">Cancel</button>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.overlay {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.35);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 100;
  padding: 1.5rem;
}

.modal {
  width: min(480px, 100%);
  max-height: 80vh;
  display: flex;
  flex-direction: column;
  padding: 1.1rem;
}

.modal-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 0.7rem;
}

.path-bar {
  font-size: 0.8rem;
  color: var(--text-muted);
  background: var(--surface-muted);
  border-radius: var(--radius-sm);
  padding: 0.4rem 0.6rem;
  margin-bottom: 0.6rem;
  word-break: break-all;
}

.entries {
  flex: 1;
  overflow-y: auto;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  min-height: 160px;
}

.entry {
  display: block;
  width: 100%;
  text-align: left;
  padding: 0.5rem 0.7rem;
  border: none;
  background: none;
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

.empty-note,
.loading-note {
  padding: 0.6rem 0.7rem;
  color: var(--text-faint);
  font-size: 0.85rem;
}

.error-text {
  color: var(--danger);
  font-size: 0.85rem;
  margin: 0 0 0.6rem;
}

.modal-actions {
  margin-top: 0.9rem;
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
}
</style>
