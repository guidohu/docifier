<script setup>
import { ref } from 'vue'
import FolderBrowser from './FolderBrowser.vue'

const props = defineProps({
  modelValue: { type: String, default: '' },
  // See FolderBrowser.
  kind: { type: String, default: 'local' },
  owncloud: { type: Object, default: () => ({}) },
  disabled: { type: Boolean, default: false },
  disabledReason: { type: String, default: '' },
})
const emit = defineEmits(['update:modelValue'])

const open = ref(false)
const chosen = ref(null)

function openPicker() {
  chosen.value = null
  open.value = true
}

function choose() {
  if (chosen.value !== null) emit('update:modelValue', chosen.value)
  open.value = false
}
</script>

<template>
  <button type="button" class="btn btn-sm" :disabled="disabled" :title="disabled ? disabledReason : ''" @click="openPicker">Browse…</button>

  <Teleport to="body">
    <div v-if="open" class="overlay" @click.self="open = false" @keydown.esc="open = false">
      <div class="modal card" role="dialog" aria-modal="true" aria-label="Choose a folder">
        <div class="modal-header">
          <strong>Choose a folder</strong>
          <button type="button" class="btn btn-sm" @click="open = false">Close</button>
        </div>

        <FolderBrowser :kind="kind" :owncloud="owncloud" :start="props.modelValue" @update:path="chosen = $event" />

        <div class="modal-actions">
          <button type="button" class="btn btn-primary" :disabled="chosen === null" @click="choose">Use this folder</button>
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
  background: rgba(10, 12, 16, 0.5);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 100;
  padding: 1.5rem;
}

.modal {
  width: min(480px, 100%);
  max-height: 85vh;
  display: flex;
  flex-direction: column;
  padding: 1.1rem;
}

.modal-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 0 0.7rem;
  margin-bottom: 0.7rem;
}

.modal-actions {
  margin-top: 0.9rem;
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
}
</style>
