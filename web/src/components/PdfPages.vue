<script setup>
// A pending document as one image per page, rendered by the server. Used
// where browsers can't show a PDF in an iframe (phones and tablets): there
// the iframe stays blank or shows only the first page.
import { ref, watch } from 'vue'
import Icon from './Icon.vue'
import { fetchPendingPages, pendingPageUrl } from '../api.js'
import { deletePages, rotatePages, splitDocument } from '../pageEdit.js'

const props = defineProps({
  id: { type: Number, required: true },
  // Only the first page, cut to a teaser; the caller makes it open the rest.
  teaser: { type: Boolean, default: false },
  // Bumped by the caller whenever the document changed.
  version: { type: Number, default: 0 },
  // With the queue item: each page gets buttons to turn it and delete it, and
  // the document can be split in two between pages.
  item: { type: Object, default: null },
})
const emit = defineEmits(['changed', 'reprocess'])

const count = ref(0)
const fileVersion = ref('')
const blank = ref([])
const failed = ref(false)
const busy = ref(false)

watch(
  () => [props.id, props.version],
  async ([id], old) => {
    failed.value = false
    // Another document: don't show the last one's pages meanwhile.
    if (id !== old?.[0]) count.value = 0
    try {
      const res = await fetchPendingPages(id)
      if (id !== props.id) return
      count.value = res.count
      fileVersion.value = res.version ?? ''
      blank.value = res.blank ?? []
    } catch {
      if (id === props.id) failed.value = true
    }
  },
  { immediate: true },
)

async function remove(n) {
  if (busy.value || !props.item) return
  busy.value = true
  try {
    if (await deletePages(props.item, [n], { blank: blank.value, onSuggestAgain: () => emit('reprocess') })) emit('changed')
  } finally {
    busy.value = false
  }
}

async function rotate(n, degrees) {
  if (busy.value || !props.item) return
  busy.value = true
  try {
    if (await rotatePages(props.item, [n], degrees, { onSuggestAgain: () => emit('reprocess') })) emit('changed', n)
  } finally {
    busy.value = false
  }
}

async function split(at) {
  if (busy.value || !props.item) return
  busy.value = true
  try {
    if (await splitDocument(props.item, at, count.value)) emit('changed')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="pdf-pages" :class="{ teaser }">
    <div v-if="failed" class="pages-note faint">
      <Icon name="alert" :size="16" /> The document couldn't be shown.
    </div>
    <template v-else-if="teaser">
      <div class="page page-teaser">
        <img :src="pendingPageUrl(id, 1, { v: fileVersion })" alt="First page of the document" />
      </div>
      <span class="teaser-hint">
        <Icon name="eye" :size="14" />
        {{ count > 1 ? `View all ${count} pages` : 'View document' }}
      </span>
    </template>
    <template v-else>
      <div v-if="!count" class="page page-loading" />
      <template v-for="n in count" :key="n">
        <button
          v-if="item && n > 1"
          type="button"
          class="btn btn-ghost btn-sm split-here"
          :disabled="busy"
          :aria-label="`Split into two documents before page ${n}`"
          @click="split(n)"
        ><Icon name="scissors" :size="14" /> Split here</button>
        <figure class="page">
          <img :src="pendingPageUrl(id, n, { v: fileVersion })" :alt="`Page ${n} of ${count}`" :loading="n > 1 ? 'lazy' : 'eager'" />
          <figcaption v-if="count > 1 || item" class="faint">
            <template v-if="count > 1">{{ n }} / {{ count }}</template><span v-if="blank.includes(n)" class="blank-tag">Blank</span>
            <template v-if="item">
              <button
                type="button"
                class="btn btn-ghost btn-sm btn-icon page-act"
                :disabled="busy"
                :aria-label="`Turn page ${n} left`"
                @click="rotate(n, -90)"
              ><Icon name="rotate-ccw" :size="15" /></button>
              <button
                type="button"
                class="btn btn-ghost btn-sm btn-icon page-act"
                :disabled="busy"
                :aria-label="`Turn page ${n} right`"
                @click="rotate(n, 90)"
              ><Icon name="rotate-cw" :size="15" /></button>
              <button
                v-if="count > 1"
                type="button"
                class="btn btn-ghost btn-sm page-act page-del"
                :disabled="busy"
                :aria-label="`Delete page ${n}`"
                @click="remove(n)"
              ><Icon name="trash" :size="13" /> Delete page</button>
            </template>
          </figcaption>
        </figure>
      </template>
    </template>
  </div>
</template>

<style scoped>
.pdf-pages {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 0.9rem;
  padding: 0.8rem;
  background: var(--surface-sunken);
}

.page {
  margin: 0;
  width: 100%;
  max-width: 900px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 0.3rem;
}

.page img {
  display: block;
  width: 100%;
  height: auto;
  background: #fff;
  box-shadow: 0 1px 3px rgba(0, 0, 0, 0.18);
}

.page-loading {
  aspect-ratio: 1 / 1.414;
  background: var(--surface-muted);
}

figcaption {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  font-size: 0.72rem;
}

.blank-tag {
  padding: 0.02rem 0.4rem;
  border-radius: 999px;
  background: var(--warning-soft);
  color: var(--warning);
  font-weight: 650;
}

.page-act {
  font-size: 0.75rem;
  color: var(--text-muted);
}

.page-del:hover:not(:disabled) {
  color: var(--danger);
}

/* Between two pages: a dashed cut line with the button in its middle. */
.split-here {
  width: 100%;
  max-width: 900px;
  gap: 0.4rem;
  font-size: 0.75rem;
  color: var(--text-muted);
}

.split-here::before,
.split-here::after {
  content: '';
  flex: 1;
  border-top: 1px dashed var(--border-strong);
}

.pages-note {
  display: flex;
  align-items: center;
  gap: 0.4rem;
  padding: 1.5rem 0;
  font-size: 0.85rem;
}

/* The teaser: the top of the first page, which is where a letter says who
   it is from and what it is about, fading out into a hint to see it all. */
.teaser {
  position: relative;
  padding: 0;
  border-radius: var(--radius);
  overflow: hidden;
}

.page-teaser {
  max-height: 46vh;
  overflow: hidden;
  align-items: stretch;
}

.page-teaser img {
  min-height: 12rem;
  box-shadow: none;
}

.teaser-hint {
  position: absolute;
  inset: auto 0 0 0;
  display: flex;
  align-items: flex-end;
  justify-content: center;
  gap: 0.35rem;
  padding: 2.5rem 0.8rem 0.7rem;
  background: linear-gradient(to bottom, transparent, var(--surface) 75%);
  font-size: 0.82rem;
  font-weight: 600;
  color: var(--accent);
}
</style>
