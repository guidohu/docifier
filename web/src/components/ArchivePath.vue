<script setup>
// A path in the archive, with the archive folder it is in shown as a tag
// when the user has several ("Family › Finance/Invoices").
import { computed } from 'vue'
import { hasSeveralArchives, splitArchivePath } from '../archivePath.js'

const props = defineProps({
  path: { type: String, default: '' },
})

const parts = computed(() => splitArchivePath(props.path))
const several = computed(() => hasSeveralArchives())
</script>

<template>
  <span class="archive-path">
    <span v-if="several && parts.archive" class="archive-tag" :title="`In the archive folder ${parts.archive}`">{{ parts.archive }}</span>
    <span v-if="parts.rest" class="rest">{{ parts.rest }}</span>
    <span v-else class="root">{{ several && parts.archive ? 'top level' : '(archive root)' }}</span>
  </span>
</template>

<style scoped>
.archive-path {
  display: inline-flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 0.1rem 0.35rem;
  min-width: 0;
}

.archive-tag {
  flex: none;
  padding: 0 0.4rem;
  border-radius: 999px;
  background: var(--accent-soft);
  color: var(--accent);
  font-size: 0.85em;
  font-weight: 600;
  white-space: nowrap;
}

.rest {
  min-width: 0;
  overflow-wrap: anywhere;
}

.root {
  color: var(--text-faint);
  font-style: italic;
}
</style>
