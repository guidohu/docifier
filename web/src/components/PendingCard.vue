<script setup>
import { ref } from 'vue'
import ConfidenceBadge from './ConfidenceBadge.vue'
import { thumbnailUrl, acceptPending, rejectPending } from '../api.js'

const props = defineProps({
  item: { type: Object, required: true },
})

// Emitted once the API call actually succeeds, so the parent list only
// drops the card when the server has confirmed the move/rejection.
const emit = defineEmits(['resolved'])

const dir = ref(props.item.suggestedDir ?? '')
const filename = ref(props.item.suggestedFilename ?? '')
const busy = ref(false)
const error = ref('')
const imgFailed = ref(false)

async function accept() {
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
  <article class="card item">
    <div class="preview">
      <img
        v-if="!imgFailed"
        :src="thumbnailUrl(item.id)"
        alt="Page preview"
        @error="imgFailed = true"
      />
      <div v-else class="preview-fallback">No preview</div>
    </div>

    <div class="fields">
      <div class="meta">
        <span v-if="item.docType" class="doc-type">{{ item.docType }}</span>
        <span v-if="item.docDate" class="doc-date">{{ item.docDate }}</span>
        <ConfidenceBadge :confidence="item.confidence" />
      </div>

      <p v-if="item.summary" class="summary">{{ item.summary }}</p>
      <p v-if="item.rationale" class="rationale">{{ item.rationale }}</p>

      <div class="field">
        <label :for="`dir-${item.id}`">Folder (relative to archive root)</label>
        <input :id="`dir-${item.id}`" v-model="dir" type="text" :disabled="busy" />
      </div>
      <div class="field">
        <label :for="`file-${item.id}`">Filename</label>
        <input
          :id="`file-${item.id}`"
          v-model="filename"
          type="text"
          :class="{ invalid: error && !filename.trim() }"
          :disabled="busy"
        />
      </div>

      <p v-if="error" class="error-text">{{ error }}</p>

      <div class="actions">
        <button class="btn btn-primary" :disabled="busy" @click="accept">
          {{ busy ? 'Working…' : 'Accept' }}
        </button>
        <button class="btn btn-danger-ghost" :disabled="busy" @click="reject">Reject</button>
      </div>
    </div>
  </article>
</template>

<style scoped>
.item {
  display: flex;
  gap: 1.1rem;
  padding: 1.1rem;
  margin-bottom: 1rem;
}

.preview {
  flex: none;
  width: 130px;
  height: 168px;
  border-radius: var(--radius-sm);
  overflow: hidden;
  background: var(--surface-muted);
  border: 1px solid var(--border);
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

.summary {
  margin: 0 0 0.3rem;
  font-size: 0.92rem;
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
