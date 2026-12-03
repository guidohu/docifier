<script setup>
// The pages of a document in the inbox, as small thumbnails in a column
// beside the PDF viewer (as in Preview or Acrobat): click one to go to it,
// turn a page with its rotate buttons, delete it with its trash button,
// split the document in two with the scissors between two pages (for a scan
// that holds more than one letter). Pages that look empty, such as the backs of single-sided letters scanned
// in duplex, are marked "Blank" and can be deleted in one go. A document of
// one page gets the column only to turn that page.
import { computed, ref, watch } from 'vue'
import Icon from './Icon.vue'
import { fetchPendingPages, pendingPageUrl } from '../api.js'
import { deletePages, rotatePages, splitDocument } from '../pageEdit.js'

const props = defineProps({
  item: { type: Object, required: true },
  // Bumped by the caller whenever the document changed.
  version: { type: Number, default: 0 },
  editable: { type: Boolean, default: true },
  current: { type: Number, default: null },
})
const emit = defineEmits(['go', 'changed', 'reprocess'])

const info = ref({ count: 0, version: '', blank: [] })
const busy = ref(false)

const blank = computed(() => info.value.blank ?? [])
// Blank pages that can go: not when that would leave nothing.
const deletableBlank = computed(() => (blank.value.length < info.value.count ? blank.value : []))

watch(
  () => [props.item.id, props.version],
  async ([id]) => {
    try {
      const res = await fetchPendingPages(id)
      if (id === props.item.id) info.value = { count: res.count ?? 0, version: res.version ?? '', blank: res.blank ?? [] }
    } catch {
      if (id === props.item.id) info.value = { count: 0, version: '', blank: [] }
    }
  },
  { immediate: true },
)

async function remove(pages) {
  if (busy.value) return
  busy.value = true
  try {
    if (await deletePages(props.item, pages, { blank: blank.value, onSuggestAgain: () => emit('reprocess') })) emit('changed')
  } finally {
    busy.value = false
  }
}

// The pages keep their numbers, so the viewer stays on the page turned.
async function rotate(n, degrees) {
  if (busy.value) return
  busy.value = true
  try {
    if (await rotatePages(props.item, [n], degrees, { onSuggestAgain: () => emit('reprocess') })) emit('changed', n)
  } finally {
    busy.value = false
  }
}

// Both parts are read again, so this document can't be edited for now.
async function split(at) {
  if (busy.value) return
  busy.value = true
  try {
    if (await splitDocument(props.item, at, info.value.count)) emit('changed')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <nav v-if="info.count > 1 || (editable && info.count === 1)" class="page-rail" aria-label="Pages">
    <div class="rail-head">
      <span class="faint">{{ info.count === 1 ? '1 page' : `${info.count} pages` }}</span>
      <button
        v-if="editable && deletableBlank.length"
        type="button"
        class="btn btn-sm btn-danger-ghost rail-blank"
        :disabled="busy"
        :title="`Delete the ${deletableBlank.length === 1 ? 'page that looks' : 'pages that look'} empty: ${deletableBlank.join(', ')}`"
        @click="remove(deletableBlank)"
      >
        <Icon name="trash" :size="13" /> {{ deletableBlank.length }} blank
      </button>
    </div>
    <ol class="rail-pages">
      <li v-for="n in info.count" :key="n" class="rail-page" :class="{ current: n === current }">
        <button
          v-if="editable && n > 1"
          type="button"
          class="rail-split"
          :disabled="busy"
          :title="`Split here: pages ${n}–${info.count} become a new document`"
          :aria-label="`Split into two documents before page ${n}`"
          @click="split(n)"
        ><span class="split-icon"><Icon name="scissors" :size="12" /></span></button>
        <button type="button" class="rail-thumb" :aria-label="`Go to page ${n}`" @click="emit('go', n)">
          <img :src="pendingPageUrl(item.id, n, { thumb: true, v: info.version })" alt="" loading="lazy" />
          <span v-if="blank.includes(n)" class="blank-tag">Blank</span>
        </button>
        <span class="rail-foot">
          <span class="page-no">{{ n }}</span>
          <span v-if="editable" class="page-acts">
            <button
              type="button"
              class="btn btn-ghost btn-sm btn-icon page-act"
              :disabled="busy"
              :title="`Turn page ${n} left`"
              :aria-label="`Turn page ${n} left`"
              @click="rotate(n, -90)"
            ><Icon name="rotate-ccw" :size="13" /></button>
            <button
              type="button"
              class="btn btn-ghost btn-sm btn-icon page-act"
              :disabled="busy"
              :title="`Turn page ${n} right`"
              :aria-label="`Turn page ${n} right`"
              @click="rotate(n, 90)"
            ><Icon name="rotate-cw" :size="13" /></button>
            <button
              v-if="info.count > 1"
              type="button"
              class="btn btn-ghost btn-sm btn-icon page-act page-del"
              :disabled="busy"
              :title="`Delete page ${n}`"
              :aria-label="`Delete page ${n}`"
              @click="remove([n])"
            ><Icon name="trash" :size="13" /></button>
          </span>
        </span>
      </li>
    </ol>
  </nav>
</template>

<style scoped>
.page-rail {
  flex: none;
  width: 116px;
  display: flex;
  flex-direction: column;
  min-height: 0;
  border-right: 1px solid var(--border);
  background: var(--surface);
}

.rail-head {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: 0.35rem;
  padding: 0.55rem 0.5rem 0.4rem;
  font-size: 0.72rem;
  text-align: center;
}

.rail-blank {
  justify-content: center;
  padding-inline: 0.3rem;
  font-size: 0.72rem;
}

.rail-pages {
  flex: 1;
  overflow-y: auto;
  margin: 0;
  padding: 0.2rem 0.55rem 0.8rem;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 0.55rem;
}

.rail-page {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 0.15rem;
}

.rail-thumb {
  position: relative;
  display: block;
  width: 100%;
  aspect-ratio: 1 / 1.414;
  padding: 0;
  border: 1px solid var(--border);
  border-radius: 3px;
  background: #fff;
  overflow: hidden;
  cursor: pointer;
}

.rail-thumb img {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: contain;
  object-position: top;
}

.rail-page.current .rail-thumb,
.rail-thumb:hover {
  border-color: var(--accent);
  box-shadow: 0 0 0 1px var(--accent);
}

/* In the gap above a page: a dashed cut line with scissors, faint while the
   pointer is over the column, clear when over the gap itself. */
.rail-split {
  position: absolute;
  left: -0.3rem;
  right: -0.3rem;
  top: -0.275rem;
  transform: translateY(-50%);
  z-index: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  height: 0.95rem;
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  opacity: 0;
}

.rail-split::before {
  content: '';
  position: absolute;
  left: 0;
  right: 0;
  top: 50%;
  border-top: 1px dashed currentColor;
}

.split-icon {
  position: relative;
  display: flex;
  padding: 0 0.2rem;
  background: var(--surface);
}

.rail-pages:hover .rail-split {
  opacity: 0.45;
}

.rail-pages .rail-split:hover:not(:disabled),
.rail-split:focus-visible {
  opacity: 1;
  color: var(--accent);
}

.rail-split:disabled {
  cursor: default;
}

.blank-tag {
  position: absolute;
  left: 50%;
  top: 50%;
  transform: translate(-50%, -50%);
  padding: 0.05rem 0.4rem;
  border-radius: 999px;
  background: var(--warning-soft);
  color: var(--warning);
  font-size: 0.68rem;
  font-weight: 650;
}

.rail-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  min-height: 24px;
  font-size: 0.72rem;
  color: var(--text-muted);
}

.page-no {
  padding-left: 0.15rem;
}

.page-acts {
  display: flex;
}

/* Out of the way until wanted; always there on touch screens. */
.page-act {
  opacity: 0;
  color: var(--text-muted);
}

/* Three of them beside the page number, in the narrow column. */
.rail-foot .page-act {
  width: 1.5rem;
}

.rail-page:hover .page-act,
.page-act:focus-visible {
  opacity: 1;
}

.page-act:hover:not(:disabled) {
  color: var(--text);
}

.page-del:hover:not(:disabled) {
  color: var(--danger);
}

@media (pointer: coarse) {
  .page-act {
    opacity: 1;
  }

  .rail-split {
    opacity: 0.6;
  }
}
</style>
