<script setup>
// The inbox: new documents on the left, the selected one in the middle, and
// where it goes on the right — like a mail client. Accept files it and moves
// on to the next; every step can be undone.
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import DecisionPanel from '../components/DecisionPanel.vue'
import ArchivePath from '../components/ArchivePath.vue'
import Icon from '../components/Icon.vue'
import PageRail from '../components/PageRail.vue'
import PdfPages from '../components/PdfPages.vue'
import SetupChecklist from '../components/SetupChecklist.vue'
import { settingsState } from '../settingsStore.js'
import { refreshStatus, setInboxCounts, statusState } from '../statusStore.js'
import { confirmDialog, toast, ui } from '../ui.js'
import { ago } from '../time.js'
import { acceptPending, combinePending, deletePending, deleteRejectedPending, fetchPending, pendingFileUrl, rejectPending, reprocessAllPending, retryPending, thumbnailUrl, undoAccepted, uploadDocuments } from '../api.js'

const processing = ref([])
const pending = ref([])
const errored = ref([])
const rejected = ref([])
const loading = ref(true)
const loadError = ref('')
const view = ref('review') // review | rejected
const selectedId = ref(null)
const mobileDetail = ref(false) // on a phone: the detail replaces the list
const docModal = ref(false) // the document, on screens too narrow for its own column
// Phones and tablets show a PDF in an iframe as a blank box or only its first
// page, so there the document is shown as page images instead.
const pageImagesQuery = window.matchMedia('(max-width: 760px), (pointer: coarse)')
const usePageImages = ref(pageImagesQuery.matches)
const onPageImagesChange = (e) => (usePageImages.value = e.matches)
const busyIds = ref(new Set())
const panel = ref(null)
const listEl = ref(null)
let timer = null

const stageLabels = {
  queued: 'Waiting in queue',
  extract: 'Reading the text',
  embed: 'Comparing with your archive',
  catalog: 'Loading your archive',
  analyze: 'Finding the date and summary',
  suggest: 'Suggesting where it goes',
  textlayer: 'Making the PDF searchable',
}

// The list in the order it is shown, so ↑/↓ follow what the eye sees.
const ordered = computed(() =>
  view.value === 'rejected'
    ? rejected.value.map((it) => ({ ...it, kind: 'rejected' }))
    : [
        ...pending.value.map((it) => ({ ...it, kind: 'pending' })),
        ...processing.value.map((it) => ({ ...it, kind: 'processing' })),
        ...errored.value.map((it) => ({ ...it, kind: 'error' })),
      ],
)

const groups = computed(() => {
  if (view.value === 'rejected') return [{ key: 'rejected', label: '', items: ordered.value }]
  const g = (kind, label) => ({ key: kind, label, items: ordered.value.filter((i) => i.kind === kind) })
  return [g('pending', 'Ready for review'), g('processing', 'Being read'), g('error', "Couldn't be read")].filter((x) => x.items.length)
})

const selected = computed(() => ordered.value.find((i) => i.id === selectedId.value) ?? null)

// Keep a valid selection: the first document when nothing (or something no
// longer listed) is selected.
watch(
  ordered,
  (list) => {
    if (!list.some((i) => i.id === selectedId.value)) selectedId.value = list[0]?.id ?? null
  },
  { immediate: true },
)

function fileName(p) {
  return (p ?? '').split(/[\\/]/).pop()
}

// What a row is called: the suggested name once there is one.
function label(it) {
  return it.kind === 'pending' && it.suggestedFilename ? it.suggestedFilename : fileName(it.sourcePath)
}

// --- the document shown, and editing it ---

// Bumped whenever the selected document's file changed (pages deleted or
// turned, documents combined), so the viewer and page thumbnails load it
// again.
const docVersion = ref(0)
// Per document, bumped whenever its file changed, so its thumbnail in the
// list isn't taken from the browser's cache.
const thumbVersions = ref({})
function bumpThumb(id) {
  thumbVersions.value = { ...thumbVersions.value, [id]: (thumbVersions.value[id] ?? 0) + 1 }
}
// The page to show in the PDF viewer, after a click on its thumbnail.
const docPage = ref(null)
watch(selectedId, () => (docPage.value = null))

// Documents being read can't be edited: the pipeline may replace the file.
const editable = computed(() => !!selected.value && selected.value.kind !== 'processing')

// The browser's own PDF viewer, minus its page sidebar: PageRail already
// shows the pages. navpanes=0 is for Chrome/Edge, pagemode=none for Firefox
// (pdf.js); Safari shows no sidebar anyway.
function frameSrc(id) {
  const params = ['navpanes=0', 'pagemode=none']
  if (docPage.value) params.unshift(`page=${docPage.value}`)
  return `${pendingFileUrl(id)}#${params.join('&')}`
}

// page: the page to stay on (after turning it); otherwise back to the start,
// as pages may have gone.
function onDocChanged(page = null) {
  docVersion.value++
  docPage.value = typeof page === 'number' ? page : null
  if (selected.value) bumpThumb(selected.value.id)
  load()
}

// --- several documents at once ---

// Checked rows, for acting on several documents at once; independent of the
// one selected (shown). Shift-click checks a range from the last one checked.
const checked = ref(new Set())
let anchorId = null
const checkedItems = computed(() => ordered.value.filter((i) => checked.value.has(i.id)))
const allChecked = computed(() => ordered.value.length > 0 && checkedItems.value.length === ordered.value.length)
const bulkBusy = ref(false)

function setChecked(ids, on) {
  const s = new Set(checked.value)
  for (const id of ids) on ? s.add(id) : s.delete(id)
  checked.value = s
}

function clearChecks() {
  checked.value = new Set()
  anchorId = null
}

function checkRange(it) {
  const list = ordered.value
  const from = list.findIndex((x) => x.id === (anchorId ?? selectedId.value))
  const to = list.findIndex((x) => x.id === it.id)
  if (from < 0 || to < 0) return setChecked([it.id], true)
  const [a, b] = from < to ? [from, to] : [to, from]
  setChecked(list.slice(a, b + 1).map((x) => x.id), true)
}

function toggleCheck(it, e) {
  if (e?.shiftKey) checkRange(it)
  else setChecked([it.id], !checked.value.has(it.id))
  anchorId = it.id
}

function toggleAll() {
  if (allChecked.value) clearChecks()
  else setChecked(ordered.value.map((i) => i.id), true)
}

// A click on a row's checkbox. Not prevented: the browser would put the box
// back as it was after Vue had already ticked it, leaving the tick out of
// step with the row. The box is set to the resulting state instead (a
// Shift-click range can leave it checked where the browser just unchecked it).
function onCheckClick(it, e) {
  toggleCheck(it, e)
  e.target.checked = checked.value.has(it.id)
}

// ⌘/Ctrl-click checks a row, Shift-click a range; a plain click shows it.
function onRowClick(it, e) {
  if (e.metaKey || e.ctrlKey) return toggleCheck(it)
  if (e.shiftKey) {
    checkRange(it)
    anchorId = it.id
    return
  }
  select(it.id)
}

watch(view, clearChecks)

const acceptable = computed(() => checkedItems.value.filter((i) => i.kind === 'pending' && i.suggestedFilename))
const rejectable = computed(() => checkedItems.value.filter((i) => i.kind === 'pending' || i.kind === 'error'))
const deletable = computed(() => checkedItems.value.filter((i) => i.kind !== 'processing'))
const canCombine = computed(() => checkedItems.value.length >= 2 && checkedItems.value.every((i) => i.kind !== 'processing'))

function plural(n, one, many = one + 's') {
  return `${n} ${n === 1 ? one : many}`
}

// Runs fn on each item one after another (the server moves one file at a
// time anyway), and returns the ids it worked for and the first error.
async function eachItem(items, fn) {
  const done = []
  let failed = 0
  let firstError = ''
  for (const it of items) {
    try {
      await fn(it)
      done.push(it.id)
    } catch (e) {
      failed++
      firstError ||= `${label(it)}: ${e.message}`
    }
  }
  setChecked(done, false)
  return { done, failed, firstError }
}

async function bulkAccept() {
  const items = acceptable.value
  const skipped = checkedItems.value.length - items.length
  const shown = items.slice(0, 6).map((i) => `${i.suggestedFilename}  →  ${i.suggestedDir || 'the top folder'}`)
  if (items.length > shown.length) shown.push(`… and ${items.length - shown.length} more`)
  if (skipped) shown.push(`${plural(skipped, 'selected document')} without a suggestion ${skipped === 1 ? 'is' : 'are'} left as ${skipped === 1 ? 'it is' : 'they are'}.`)
  const ok = await confirmDialog({
    title: `File ${plural(items.length, 'document')} as suggested?`,
    message: 'Each goes to the folder and under the name shown in the list.',
    details: shown,
    confirmLabel: `File ${items.length}`,
  })
  if (!ok) return
  bulkBusy.value = true
  try {
    const { done, failed, firstError } = await eachItem(items, (it) =>
      acceptPending(it.id, (it.suggestedDir ?? '').trim(), it.suggestedFilename.trim()),
    )
    if (done.length) {
      toast(`Filed ${plural(done.length, 'document')}.`, {
        tone: 'success',
        action: { label: 'Undo', run: () => undoMany(done) },
      })
    }
    if (failed) toast(`${plural(failed, 'document')} couldn't be filed — ${firstError}`, { tone: 'error' })
    await load()
    refreshStatus()
  } finally {
    bulkBusy.value = false
  }
}

async function undoMany(ids) {
  let failed = 0
  let firstError = ''
  for (const id of ids) {
    try {
      await undoAccepted(id)
    } catch (e) {
      failed++
      firstError ||= e.message
    }
  }
  view.value = 'review'
  await load()
  refreshStatus()
  if (failed) toast(`${plural(failed, 'document')} couldn't be moved back: ${firstError}`, { tone: 'error' })
  else toast('Moved back to your inbox.', { tone: 'info' })
}

async function bulkReject() {
  const items = rejectable.value
  bulkBusy.value = true
  try {
    const { done, failed, firstError } = await eachItem(items, (it) => rejectPending(it.id))
    if (done.length) toast(`${plural(done.length, 'document')} not filed — find ${done.length === 1 ? 'it' : 'them'} under “Not filed”.`, { tone: 'info' })
    if (failed) toast(`${plural(failed, 'document')} couldn't be set aside — ${firstError}`, { tone: 'error' })
    await load()
  } finally {
    bulkBusy.value = false
  }
}

async function bulkDelete() {
  const items = deletable.value
  const skipped = checkedItems.value.length - items.length
  const details = ["This can't be undone.", 'To keep the files but not file them, use “Don’t file” instead.']
  if (skipped) details.push(`${plural(skipped, 'document')} being read ${skipped === 1 ? 'is' : 'are'} left alone.`)
  const ok = await confirmDialog({
    title: `Delete ${plural(items.length, 'document')}?`,
    message: `The ${items.length === 1 ? 'file is' : 'files are'} deleted from your inbox folder and removed from this list.`,
    details,
    confirmLabel: 'Delete',
    danger: true,
  })
  if (!ok) return
  bulkBusy.value = true
  try {
    const { done, failed, firstError } = await eachItem(items, (it) => deletePending(it.id))
    if (done.length) toast(`Deleted ${plural(done.length, 'document')}.`, { tone: 'info' })
    if (failed) toast(`${plural(failed, 'document')} couldn't be deleted — ${firstError}`, { tone: 'error' })
    await load()
  } finally {
    bulkBusy.value = false
  }
}

// Joins the checked documents into the first one, in the order of the list
// (the order they were scanned in), which is then read again.
async function combine() {
  const items = checkedItems.value
  const ok = await confirmDialog({
    title: `Combine ${items.length} documents into one?`,
    message: `Their pages are joined in this order into ${fileName(items[0].sourcePath)}, which then gets a new suggestion.`,
    details: [
      ...items.map((it, i) => `${i + 1}. ${label(it)}`),
      `The other ${items.length === 2 ? 'file is' : 'files are'} deleted from your inbox folder.`,
    ],
    confirmLabel: 'Combine',
  })
  if (!ok) return
  bulkBusy.value = true
  try {
    const res = await combinePending(items.map((i) => i.id))
    clearChecks()
    view.value = 'review'
    await load()
    selectedId.value = res.id
    docVersion.value++
    bumpThumb(res.id)
    if (res.failed) toast(res.error, { tone: 'error' })
    else toast(`Combined into ${fileName(items[0].sourcePath)}. Reading it again…`, { tone: 'success' })
  } catch (e) {
    toast(e.message || "Couldn't combine them.", { tone: 'error' })
  } finally {
    bulkBusy.value = false
  }
}


// --- adding documents: PDFs dropped on the list ---

// The landing zone shows while files from the computer are dragged over the
// list. dragenter and dragleave fire for every element crossed on the way,
// so they are counted.
let dragDepth = 0
const dropActive = ref(false)
const dropRefused = ref(false) // what is dragged is known to hold no PDF
const dropTarget = ref('') // with several inbox folders: the one under the pointer
const uploading = ref(null) // { count, pct } while documents are being sent

// With several inbox folders, each is a target of its own.
const uploadTargets = computed(() => (settingsState.uploads.length > 1 ? settingsState.uploads.map((u) => u.name).filter(Boolean) : []))

function isFileDrag(e) {
  return [...(e.dataTransfer?.types ?? [])].includes('Files')
}

function isPDF(file) {
  return file.type === 'application/pdf' || /\.pdf$/i.test(file.name)
}

// While dragging, browsers reveal only the files' types (Safari not even
// those), so this can only tell when there is surely no PDF.
function dragHoldsNoPDF(e) {
  const files = [...(e.dataTransfer?.items ?? [])].filter((i) => i.kind === 'file')
  return files.length > 0 && files.every((i) => i.type && i.type !== 'application/pdf')
}

function onDragEnter(e) {
  if (!isFileDrag(e)) return
  e.preventDefault()
  dragDepth++
  dropActive.value = true
  dropRefused.value = dragHoldsNoPDF(e)
}

function onDragOver(e) {
  if (!isFileDrag(e)) return
  e.preventDefault()
  e.dataTransfer.dropEffect = dropRefused.value || uploading.value ? 'none' : 'copy'
}

function onDragLeave(e) {
  if (!isFileDrag(e)) return
  dragDepth = Math.max(0, dragDepth - 1)
  if (dragDepth === 0) endDrag()
}

function endDrag() {
  dragDepth = 0
  dropActive.value = false
  dropTarget.value = ''
}

function onDrop(e, folder = '') {
  if (!isFileDrag(e)) return
  e.preventDefault()
  e.stopPropagation()
  endDrag()
  if (!uploading.value) addDocuments([...e.dataTransfer.files], folder)
}

// A file dropped anywhere else on the page must not make the browser leave
// the app to show it.
function guardWindowDrop(e) {
  if (!isFileDrag(e) || e.defaultPrevented) return
  e.preventDefault()
  if (e.type === 'dragover') e.dataTransfer.dropEffect = 'none'
  else endDrag()
}

async function addDocuments(files, folder) {
  const pdfs = files.filter(isPDF)
  const others = files.filter((f) => !isPDF(f))
  if (others.length) {
    const what = others.length === 1 ? `${others[0].name} isn't a PDF` : `${others.length} files aren't PDFs`
    toast(`${what} — only PDFs can be added.`, { tone: 'error' })
  }
  if (!pdfs.length) return
  view.value = 'review'
  uploading.value = { count: pdfs.length, pct: 0 }
  try {
    const res = await uploadDocuments(pdfs, {
      folder,
      onProgress: (p) => (uploading.value = { count: pdfs.length, pct: Math.round(p * 100) }),
    })
    const added = res.files.filter((f) => f.path)
    const failed = res.files.filter((f) => !f.path)
    if (added.length) {
      const one = added.length === 1
      toast(`Added ${plural(added.length, 'document')} — reading ${one ? 'it' : 'them'} now.`, { tone: 'success' })
    }
    if (failed.length) {
      const what = failed.length === 1 ? failed[0].name : plural(failed.length, 'document')
      toast(`${what} couldn't be added — ${failed[0].error}`, { tone: 'error' })
    }
    await load()
    // They are in the list already, being read: show the first of them.
    const first = added.find((f) => f.id && ordered.value.some((i) => i.id === f.id))
    if (first) {
      select(first.id, { openDetail: false })
      scrollSelectedIntoView()
    }
  } catch (e) {
    toast(e.message || "Couldn't add the documents.", { tone: 'error' })
  } finally {
    uploading.value = null
  }
}

async function load() {
  try {
    const data = await fetchPending()
    processing.value = data.processing ?? []
    pending.value = data.pending ?? []
    errored.value = data.errored ?? []
    rejected.value = [...(data.rejected ?? [])].reverse()
    loadError.value = ''
    // Forget checks of documents no longer listed (filed, deleted, combined).
    const listed = new Set(ordered.value.map((i) => i.id))
    if ([...checked.value].some((id) => !listed.has(id))) checked.value = new Set([...checked.value].filter((id) => listed.has(id)))
    setInboxCounts({
      pending: pending.value.length,
      processing: processing.value.length,
      errored: errored.value.length,
      rejected: rejected.value.length,
    })
  } catch (e) {
    loadError.value = e.message || "Couldn't load the inbox."
  } finally {
    loading.value = false
    reschedule()
  }
}

// Faster while documents are being read, so progress feels live.
function reschedule() {
  clearTimeout(timer)
  timer = setTimeout(load, processing.value.length > 0 ? 2000 : 8000)
}

function select(id, { openDetail = true } = {}) {
  selectedId.value = id
  if (openDetail) mobileDetail.value = true
}

async function scrollSelectedIntoView() {
  await nextTick()
  listEl.value?.querySelector('.row.selected')?.scrollIntoView({ block: 'nearest' })
}

function move(delta) {
  const list = ordered.value
  if (!list.length) return
  const i = list.findIndex((x) => x.id === selectedId.value)
  const next = list[Math.min(list.length - 1, Math.max(0, (i < 0 ? 0 : i) + delta))]
  select(next.id, { openDetail: false })
  scrollSelectedIntoView()
}

// After filing or setting aside the selected one, go on with the next.
function selectNextAfter(id) {
  const list = ordered.value
  const i = list.findIndex((x) => x.id === id)
  const rest = list.filter((x) => x.id !== id)
  selectedId.value = (rest[i] ?? rest[i - 1] ?? null)?.id ?? null
  if (!selectedId.value) mobileDetail.value = false
}

function onAccepted({ id, dir, filename }) {
  selectNextAfter(id)
  pending.value = pending.value.filter((p) => p.id !== id)
  setInboxCounts({ pending: pending.value.length })
  toast(`Filed as ${filename}${dir ? ` in ${dir}` : ''}`, {
    tone: 'success',
    action: { label: 'Undo', run: () => undo(id) },
  })
  load()
}

async function undo(id) {
  try {
    await undoAccepted(id)
    view.value = 'review'
    await load()
    selectedId.value = id
    toast('Moved back to your inbox.', { tone: 'info' })
    refreshStatus()
  } catch (e) {
    toast(e.message || "Couldn't undo.", { tone: 'error' })
  }
}

function onRejected(id) {
  selectNextAfter(id)
  toast('Not filed — it stays in your inbox folder. Find it under “Not filed”.', { tone: 'info' })
  load()
}

async function withBusy(id, fn) {
  busyIds.value = new Set([...busyIds.value, id])
  try {
    await fn()
  } finally {
    const s = new Set(busyIds.value)
    s.delete(id)
    busyIds.value = s
  }
}

function retry(item) {
  return withBusy(item.id, async () => {
    try {
      await retryPending(item.id)
      if (item.kind === 'rejected') toast('Reading it again — it will be back under “To review”.', { tone: 'info' })
      await load()
    } catch (e) {
      toast(e.message || "Couldn't start it again.", { tone: 'error' })
    }
  })
}

function dismiss(item) {
  return withBusy(item.id, async () => {
    try {
      await rejectPending(item.id)
      selectNextAfter(item.id)
      await load()
    } catch (e) {
      toast(e.message || "Couldn't set it aside.", { tone: 'error' })
    }
  })
}

// Deletes a document that shouldn't be filed at all — scanned with the wrong
// settings, unreadable, a blank page — from the inbox folder, after asking.
async function remove(item) {
  const ok = await confirmDialog({
    title: `Delete ${fileName(item.sourcePath)}?`,
    message: 'The file is deleted from your inbox folder and removed from this list.',
    details: ["This can't be undone.", 'To keep the file but not file it, use “Don’t file” instead.'],
    confirmLabel: 'Delete',
    danger: true,
  })
  if (!ok) return
  return withBusy(item.id, async () => {
    try {
      await deletePending(item.id)
      selectNextAfter(item.id)
      await load()
      toast('Deleted.', { tone: 'info' })
    } catch (e) {
      toast(e.message || "Couldn't delete it.", { tone: 'error' })
    }
  })
}

const deletingAll = ref(false)
async function deleteAllRejected() {
  const count = rejected.value.length
  const ok = await confirmDialog({
    title: `Delete ${count === 1 ? 'the document' : `all ${count} documents`} under “Not filed”?`,
    message: `${count === 1 ? 'The file is' : 'The files are'} deleted from your inbox folder and removed from this list.`,
    details: ["This can't be undone.", 'Documents waiting under “To review” are left alone.'],
    confirmLabel: 'Delete all',
    danger: true,
  })
  if (!ok) return
  deletingAll.value = true
  try {
    const res = await deleteRejectedPending()
    if (res?.failed) {
      toast(`${res.failed} couldn't be deleted: ${res.error}`, { tone: 'error' })
    } else {
      toast(`Deleted ${res?.deleted ?? count} document${(res?.deleted ?? count) === 1 ? '' : 's'}.`, { tone: 'info' })
    }
    await load()
  } catch (e) {
    toast(e.message || "Couldn't delete them.", { tone: 'error' })
  } finally {
    deletingAll.value = false
  }
}

const reprocessingAll = ref(false)
async function reprocessAll() {
  const count = pending.value.length + errored.value.length
  const ok = await confirmDialog({
    title: `Suggest again for ${count} document${count === 1 ? '' : 's'}?`,
    message: 'Every document waiting here is read again and gets a fresh suggestion, one after another.',
    details: ['Changes you made in the fields are lost.', 'Documents under “Not filed” are left alone.'],
    confirmLabel: 'Suggest again',
  })
  if (!ok) return
  reprocessingAll.value = true
  try {
    const res = await reprocessAllPending()
    if (res?.skipped) toast(`${res.skipped} document${res.skipped === 1 ? ' was' : 's were'} skipped because the file no longer exists.`, { tone: 'info' })
    await load()
  } catch (e) {
    toast(e.message || "Couldn't start.", { tone: 'error' })
  } finally {
    reprocessingAll.value = false
  }
}

// Starts reading every document that failed again. Each retry only queues
// the work, so the server still reads them one after another.
const retryingAll = ref(false)
async function retryAllFailed() {
  const items = errored.value.filter((it) => !busyIds.value.has(it.id))
  if (!items.length) return
  retryingAll.value = true
  try {
    const results = await Promise.allSettled(items.map((it) => retryPending(it.id)))
    const failed = results.filter((r) => r.status === 'rejected').length
    if (failed) toast(`${failed} of ${items.length} couldn't be started again.`, { tone: 'error' })
    await load()
  } finally {
    retryingAll.value = false
  }
}

// --- keyboard ---

function typingIn(el) {
  return el && (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA' || el.tagName === 'SELECT' || el.isContentEditable)
}

function onKey(e) {
  if (ui.dialog || e.defaultPrevented) return
  if (document.querySelector('.modal-overlay')) return
  if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
    if (selected.value?.kind === 'pending') {
      e.preventDefault()
      panel.value?.accept()
    }
    return
  }
  if (typingIn(e.target) || e.metaKey || e.ctrlKey || e.altKey) return
  if (e.key === 'Escape' && checked.value.size) {
    e.preventDefault()
    clearChecks()
  } else if (e.key === 'x' && selected.value) {
    e.preventDefault()
    toggleCheck(selected.value)
  } else if (e.key === 'Delete' || e.key === 'Backspace') {
    if (checked.value.size) {
      e.preventDefault()
      if (deletable.value.length && !bulkBusy.value) bulkDelete()
    } else if (selected.value && selected.value.kind !== 'processing') {
      e.preventDefault()
      remove(selected.value)
    }
  } else if (e.key === 'ArrowDown' || e.key === 'j') {
    e.preventDefault()
    move(1)
  } else if (e.key === 'ArrowUp' || e.key === 'k') {
    e.preventDefault()
    move(-1)
  }
}

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)

// --- setup and health ---

const noFolders = computed(() => settingsState.uploads.length === 0 || settingsState.archives.length === 0)

const enginesProblem = computed(() => {
  const { ollama, ocr } = statusState.engines
  const errs = [ollama && !ollama.ok && ollama.error, ocr && !ocr.ok && ocr.error].filter(Boolean)
  return errs.join(' · ')
})

const indexNote = computed(() => {
  const s = statusState.index
  // With the engines down, that is the one thing worth saying.
  if (!s || enginesProblem.value) return null
  if (s.running && s.total) return { tone: 'info', pct: Math.round((s.done / s.total) * 100) }
  if (!s.running && !s.catalogCount) return { tone: 'warning' }
  return null
})

const inboxFolderNames = computed(() => settingsState.uploads.map((u) => u.name || u.path || 'Scanner').join(', '))

onMounted(() => {
  window.addEventListener('keydown', onKey)
  window.addEventListener('dragover', guardWindowDrop)
  window.addEventListener('drop', guardWindowDrop)
  pageImagesQuery.addEventListener('change', onPageImagesChange)
  if (noFolders.value) {
    loading.value = false
    return
  }
  load()
})
onUnmounted(() => {
  clearTimeout(timer)
  window.removeEventListener('keydown', onKey)
  window.removeEventListener('dragover', guardWindowDrop)
  window.removeEventListener('drop', guardWindowDrop)
  pageImagesQuery.removeEventListener('change', onPageImagesChange)
})
</script>

<template>
  <div v-if="noFolders" class="setup-wrap">
    <SetupChecklist />
  </div>

  <div v-else class="inbox" :class="{ 'detail-open': mobileDetail }">
    <!-- The list -->
    <aside
      class="list-pane"
      aria-label="Documents"
      @dragenter="onDragEnter"
      @dragover="onDragOver"
      @dragleave="onDragLeave"
      @drop="onDrop($event)"
    >
      <!-- With documents checked: what can be done with all of them. -->
      <div v-if="checked.size" class="bulk-bar" role="toolbar" aria-label="Selected documents">
        <div class="bulk-top">
          <label class="bulk-count">
            <input type="checkbox" :checked="allChecked" :indeterminate="!allChecked" aria-label="Select all" @change="toggleAll" />
            {{ checked.size }} selected
          </label>
          <span class="bulk-top-actions">
            <button
              type="button"
              class="btn btn-sm btn-icon btn-danger-ghost"
              :disabled="bulkBusy || !deletable.length"
              title="Delete them from your inbox folder"
              aria-label="Delete selected"
              @click="bulkDelete"
            ><Icon name="trash" /></button>
            <button type="button" class="btn btn-sm btn-icon btn-ghost" title="Clear the selection (Esc)" aria-label="Clear selection" @click="clearChecks">
              <Icon name="x" />
            </button>
          </span>
        </div>
        <div class="bulk-actions">
          <button
            v-if="view === 'review'"
            type="button"
            class="btn btn-sm btn-primary"
            :disabled="bulkBusy || !acceptable.length"
            :title="acceptable.length ? `File ${plural(acceptable.length, 'document')} as suggested` : 'None of these has a suggestion yet'"
            @click="bulkAccept"
          ><Icon name="check" /> Accept</button>
          <button
            v-if="view === 'review'"
            type="button"
            class="btn btn-sm"
            :disabled="bulkBusy || !rejectable.length"
            title="Leave them in your inbox folder without filing them"
            @click="bulkReject"
          >Don't file</button>
          <button
            type="button"
            class="btn btn-sm"
            :disabled="bulkBusy || !canCombine"
            :title="canCombine ? 'Join them into one document, in the order of the list' : 'Select two or more documents that are not being read'"
            @click="combine"
          ><Icon name="layers" /> Combine</button>
        </div>
      </div>

      <div v-else class="list-head">
        <div class="seg" role="tablist">
          <button type="button" role="tab" :aria-selected="view === 'review'" :class="{ active: view === 'review' }" @click="view = 'review'">
            To review <span class="count-badge">{{ pending.length }}</span>
          </button>
          <button type="button" role="tab" :aria-selected="view === 'rejected'" :class="{ active: view === 'rejected' }" @click="view = 'rejected'">
            Not filed <span class="count-badge">{{ rejected.length }}</span>
          </button>
        </div>
        <button
          v-if="view === 'review' && pending.length + errored.length > 0"
          type="button"
          class="btn btn-ghost btn-sm btn-icon"
          :disabled="reprocessingAll"
          title="Suggest again for every document waiting here"
          aria-label="Suggest again for all"
          @click="reprocessAll"
        ><Icon name="refresh" /></button>
        <button
          v-if="view === 'rejected' && rejected.length > 0"
          type="button"
          class="btn btn-ghost btn-sm btn-icon btn-danger-ghost"
          :disabled="deletingAll"
          title="Delete every document under “Not filed”"
          aria-label="Delete all not filed"
          @click="deleteAllRejected"
        ><Icon name="trash" /></button>
      </div>

      <div class="banners">
        <div v-if="enginesProblem" class="alert alert-danger">
          <Icon name="alert" />
          <div class="alert-body">
            <strong>New documents can't be read right now.</strong>
            <p>{{ enginesProblem }}. They wait here until it's back.</p>
          </div>
        </div>
        <div v-if="settingsState.problem" class="alert alert-warning">
          <Icon name="alert" />
          <div class="alert-body">
            {{ settingsState.problem }}
            <p><RouterLink to="/settings">Check your folders</RouterLink></p>
          </div>
        </div>
        <div v-if="indexNote?.tone === 'info'" class="alert alert-info">
          <Icon name="info" />
          <div class="alert-body">
            {{ settingsState.archives.length > 1 ? 'Your archives are' : 'Your archive is' }} being indexed ({{ indexNote.pct }}%). Suggestions get better as the index fills in.
          </div>
        </div>
        <div v-else-if="indexNote?.tone === 'warning'" class="alert alert-warning">
          <Icon name="info" />
          <div class="alert-body">
            {{ settingsState.archives.length > 1 ? "Your archives aren't" : "Your archive isn't" }} indexed yet, so suggestions have nothing to compare with.
            <p><RouterLink to="/archive">Go to Archives</RouterLink></p>
          </div>
        </div>
        <p v-if="loadError" class="alert alert-danger"><Icon name="alert" /><span class="alert-body">{{ loadError }}</span></p>
        <div v-if="uploading" class="alert alert-info upload-note" aria-live="polite">
          <span class="spinner" />
          <div class="alert-body">
            <template v-if="uploading.pct < 100">Sending {{ plural(uploading.count, 'document') }}… {{ uploading.pct }}%</template>
            <template v-else>Saving {{ plural(uploading.count, 'document') }} in your inbox folder…</template>
            <div class="progress" :class="{ indeterminate: uploading.pct >= 100 }"><div :style="{ width: uploading.pct + '%' }" /></div>
          </div>
        </div>
      </div>

      <div v-if="loading" class="list-skeleton">
        <div v-for="n in 4" :key="n" class="skeleton" />
      </div>

      <div v-else-if="!ordered.length" class="list-empty">
        <template v-if="view === 'review'">
          <Icon name="check-circle" :size="28" />
          <strong>All caught up</strong>
          <span>New documents in {{ inboxFolderNames }} appear here — or drop PDFs here to add them.</span>
        </template>
        <template v-else>
          <strong>Nothing set aside</strong>
          <span>Documents you choose not to file are kept here.</span>
        </template>
      </div>

      <div
        v-else
        ref="listEl"
        class="list"
        :class="{ checking: checked.size > 0 }"
        role="listbox"
        aria-label="Documents"
        aria-multiselectable="true"
        tabindex="-1"
      >
        <template v-for="g in groups" :key="g.key">
          <h3 v-if="g.label" class="group">
            {{ g.label }}
            <span class="group-end">
              <button
                v-if="g.key === 'error'"
                type="button"
                class="btn btn-ghost btn-sm btn-icon group-action"
                :disabled="retryingAll"
                title="Try reading every document here again"
                aria-label="Retry all that couldn't be read"
                @click="retryAllFailed"
              ><Icon name="refresh" /></button>
              <span>{{ g.items.length }}</span>
            </span>
          </h3>
          <div
            v-for="it in g.items"
            :key="it.id"
            role="option"
            tabindex="0"
            class="row"
            :class="[{ selected: it.id === selectedId, checked: checked.has(it.id) }, 'row-' + it.kind]"
            :aria-selected="it.id === selectedId"
            @click="onRowClick(it, $event)"
            @keydown.enter.self.prevent="select(it.id)"
            @keydown.space.self.prevent="toggleCheck(it)"
          >
            <input
              type="checkbox"
              class="row-check"
              :checked="checked.has(it.id)"
              :aria-label="`Select ${label(it)}`"
              :title="`Select (x) — ${isMac ? '⌘' : 'Ctrl'}-click or Shift-click a row also selects`"
              @click.stop="onCheckClick(it, $event)"
            />
            <span class="thumb">
              <img v-if="it.kind !== 'processing'" :src="thumbnailUrl(it.id, thumbVersions[it.id])" alt="" loading="lazy" @error="$event.target.style.display = 'none'" />
              <Icon name="file" :size="18" />
            </span>
            <span class="row-main">
              <span class="row-title" :class="{ mono: it.kind !== 'pending' || !it.suggestedFilename }">
                {{ label(it) }}
              </span>
              <span v-if="it.kind === 'pending'" class="row-sub">
                <Icon name="folder" :size="12" /> <ArchivePath :path="it.suggestedDir ?? ''" />
              </span>
              <span v-else-if="it.kind === 'processing'" class="row-sub">
                <span class="spinner" /> {{ stageLabels[it.stage] ?? 'Waiting to be read' }}
              </span>
              <span v-else-if="it.kind === 'error'" class="row-sub err">
                <Icon name="alert" :size="12" /> {{ stageLabels[it.errorStage] ? `Failed while ${stageLabels[it.errorStage].toLowerCase()}` : 'Failed' }}
              </span>
              <span v-else class="row-sub">{{ it.docType || 'Not filed' }}</span>
              <span v-if="it.kind === 'processing'" class="progress row-progress" :class="{ indeterminate: !it.stageProgress }">
                <div :style="{ width: Math.round((it.stageProgress ?? 0) * 100) + '%' }" />
              </span>
            </span>
            <span class="row-meta">
              <span class="faint row-age">{{ ago(it.createdAt) }}</span>
              <button
                v-if="it.kind !== 'processing'"
                type="button"
                class="btn btn-ghost btn-sm btn-icon row-del"
                :disabled="busyIds.has(it.id)"
                title="Delete this scan"
                :aria-label="`Delete ${label(it)}`"
                @click.stop="remove(it)"
              ><Icon name="trash" :size="14" /></button>
              <span v-if="it.kind === 'pending' && it.confidence < 0.5" class="check-tag" title="Low confidence — have a closer look">Check</span>
            </span>
          </div>
        </template>
      </div>

      <footer class="list-foot faint">
        <span><span class="kbd">↑</span> <span class="kbd">↓</span> move</span>
        <span><span class="kbd">{{ isMac ? '⌘' : 'Ctrl' }}</span> <span class="kbd">↵</span> accept</span>
        <RouterLink :to="{ name: 'archive', query: { tab: 'recent' } }" class="foot-link">Recently filed</RouterLink>
      </footer>

      <!-- The landing zone for PDFs dragged in from the computer. -->
      <div v-if="dropActive" class="drop-zone" :class="{ refused: dropRefused || uploading }">
        <template v-if="uploading">
          <span class="spinner big" />
          <strong>Still adding the last ones…</strong>
          <span>Drop more once they're in.</span>
        </template>
        <template v-else-if="dropRefused">
          <Icon name="alert" :size="30" />
          <strong>Only PDFs can be added</strong>
        </template>
        <template v-else>
          <Icon name="upload" :size="30" />
          <strong>Drop to add to “To review”</strong>
          <span v-if="!uploadTargets.length">They are saved in your inbox folder and read right away.</span>
          <template v-else>
            <span>Into which inbox folder?</span>
            <div class="drop-targets">
              <div
                v-for="name in uploadTargets"
                :key="name"
                class="drop-target"
                :class="{ hot: dropTarget === name }"
                @dragenter="dropTarget = name"
                @dragleave="dropTarget === name && (dropTarget = '')"
                @drop="onDrop($event, name)"
              >
                <Icon name="inbox" /> {{ name }}
              </div>
            </div>
            <span class="faint small">Dropped anywhere else, they go into {{ uploadTargets[0] }}.</span>
          </template>
        </template>
      </div>
    </aside>

    <!-- The document -->
    <section class="doc-pane" aria-label="Document preview">
      <template v-if="selected">
        <PageRail
          v-if="editable"
          :item="selected"
          :version="docVersion"
          :current="docPage"
          @go="docPage = $event"
          @changed="onDocChanged"
          @reprocess="load"
        />
        <iframe :key="`${selected.id}-${docVersion}-${docPage}`" class="doc-frame" :src="frameSrc(selected.id)" title="Document preview" />
      </template>
      <div v-else class="doc-empty faint">
        <Icon name="file" :size="40" />
        <span>Select a document to see it here.</span>
      </div>
    </section>

    <!-- Where it goes -->
    <section class="panel-pane" aria-label="Where it goes">
      <div class="panel-top">
        <button type="button" class="btn btn-ghost btn-sm back" @click="mobileDetail = false">
          <Icon name="chevron-left" /> Inbox
        </button>
        <button v-if="selected" type="button" class="btn btn-sm show-doc" @click="docModal = true">
          <Icon name="eye" /> View document
        </button>
      </div>

      <!-- On a phone the document has no column of its own: the top of its
           first page, so it's clear what it is before judging where it goes. -->
      <button
        v-if="selected"
        type="button"
        class="mobile-preview"
        aria-label="View the whole document"
        @click="docModal = true"
      >
        <PdfPages :id="selected.id" :version="docVersion" teaser />
      </button>

      <div v-if="!selected" class="panel-empty faint">
        <template v-if="!loading">Nothing selected.</template>
      </div>

      <DecisionPanel
        v-else-if="selected.kind === 'pending'"
        ref="panel"
        :key="selected.id"
        :item="selected"
        @accepted="onAccepted"
        @rejected="onRejected"
        @reprocess="load"
        @delete="remove"
      />

      <div v-else-if="selected.kind === 'processing'" class="state-view">
        <span class="spinner big" />
        <h2>Reading this document…</h2>
        <p class="mono faint">{{ selected.sourcePath }}</p>
        <p>{{ stageLabels[selected.stage] ?? 'Waiting for its turn' }}<template v-if="selected.stageDetail"> · {{ selected.stageDetail }}</template></p>
        <div class="progress" :class="{ indeterminate: !selected.stageProgress }">
          <div :style="{ width: Math.round((selected.stageProgress ?? 0) * 100) + '%' }" />
        </div>
        <p class="faint small">This usually takes under a minute. The suggestion appears here when it's ready.</p>
        <details v-if="selected.stageOutput" class="live">
          <summary>Show live output</summary>
          <pre :ref="(el) => { if (el) el.scrollTop = el.scrollHeight }">{{ selected.stageOutput }}</pre>
        </details>
      </div>

      <div v-else-if="selected.kind === 'error'" class="state-view">
        <Icon name="alert" :size="28" class="err-icon" />
        <h2>This document couldn't be read</h2>
        <p class="mono faint">{{ selected.sourcePath }}</p>
        <pre class="err-msg">{{ selected.error }}</pre>
        <p class="faint small">
          Often the language model or OCR service wasn't reachable. Once it's back, try again.
        </p>
        <div class="state-actions">
          <button type="button" class="btn btn-primary" :disabled="busyIds.has(selected.id)" @click="retry(selected)">
            <Icon name="refresh" /> Try again
          </button>
          <button type="button" class="btn" :disabled="busyIds.has(selected.id)" @click="dismiss(selected)">Don't file</button>
          <button type="button" class="btn btn-danger-ghost" :disabled="busyIds.has(selected.id)" @click="remove(selected)">
            <Icon name="trash" /> Delete
          </button>
        </div>
      </div>

      <div v-else class="state-view">
        <h2 class="cap">{{ selected.docType || 'Not filed' }}</h2>
        <p class="mono faint">{{ selected.sourcePath }}</p>
        <p v-if="selected.summary">{{ selected.summary }}</p>
        <p class="faint small">
          You chose not to file this document. It stays in your inbox folder and Docifier leaves it alone.
          <template v-if="selected.suggestedDir">It was suggested for <span class="mono">{{ selected.suggestedDir }}</span>.</template>
        </p>
        <div class="state-actions">
          <button type="button" class="btn btn-primary" :disabled="busyIds.has(selected.id)" @click="retry(selected)">
            <Icon name="undo" /> Review again
          </button>
          <button type="button" class="btn btn-danger-ghost" :disabled="busyIds.has(selected.id)" @click="remove(selected)">
            <Icon name="trash" /> Delete
          </button>
        </div>
      </div>
    </section>

    <Teleport to="body">
      <div v-if="docModal && selected" class="modal-overlay" @click.self="docModal = false">
        <div class="modal modal-wide" role="dialog" aria-modal="true" aria-label="Document" tabindex="-1" @keydown.esc="docModal = false">
          <div class="modal-header">
            <h2 class="mono">{{ fileName(selected.sourcePath) }}</h2>
            <div class="page-actions">
              <a class="btn btn-sm" :href="pendingFileUrl(selected.id)" target="_blank" rel="noopener"><Icon name="external" /> New tab</a>
              <button type="button" class="btn btn-sm" @click="docModal = false">Close</button>
            </div>
          </div>
          <PdfPages
            v-if="usePageImages"
            :id="selected.id"
            :version="docVersion"
            :item="editable ? selected : null"
            class="modal-pages"
            @changed="onDocChanged"
            @reprocess="load"
          />
          <div v-else class="modal-doc">
            <PageRail
              v-if="editable"
              :item="selected"
              :version="docVersion"
              :current="docPage"
              @go="docPage = $event"
              @changed="onDocChanged"
              @reprocess="load"
            />
            <iframe :key="`${selected.id}-${docVersion}-${docPage}`" class="modal-frame" :src="frameSrc(selected.id)" title="Document" />
          </div>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.setup-wrap {
  max-width: 760px;
  margin: 0 auto;
  padding: 2rem 1.5rem;
}

.inbox {
  display: grid;
  grid-template-columns: 340px minmax(0, 1fr) 440px;
  height: 100%;
}

/* --- list --- */

.list-pane {
  position: relative;
  display: flex;
  flex-direction: column;
  min-height: 0;
  border-right: 1px solid var(--border);
  background: var(--surface);
}

.list-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.5rem;
  padding: 0.75rem 0.8rem 0.6rem;
}

.bulk-bar {
  display: flex;
  flex-direction: column;
  gap: 0.35rem;
  margin: 0.55rem 0.5rem 0.45rem;
  padding: 0.4rem 0.45rem 0.4rem 0.6rem;
  border-radius: var(--radius);
  background: var(--accent-soft);
}

.bulk-count {
  display: flex;
  align-items: center;
  gap: 0.45rem;
  font-size: 0.82rem;
  font-weight: 600;
  white-space: nowrap;
}

.bulk-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.bulk-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0.3rem;
}

.bulk-top-actions {
  display: flex;
  gap: 0.2rem;
}

.banners {
  padding: 0 0.8rem;
}

.banners .alert {
  font-size: 0.8rem;
  margin-bottom: 0.6rem;
}

.list-skeleton {
  padding: 0.5rem 0.8rem;
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
}

.list-skeleton .skeleton {
  height: 64px;
}

/* --- dropping PDFs on the list --- */

.drop-zone {
  position: absolute;
  inset: 0.5rem;
  z-index: 5;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 0.4rem;
  padding: 1.5rem;
  border: 2px dashed var(--accent);
  border-radius: var(--radius-lg);
  background: color-mix(in srgb, var(--accent-soft) 92%, transparent);
  color: var(--text-muted);
  font-size: 0.85rem;
  text-align: center;
  animation: drop-in 0.12s ease-out;
}

.drop-zone > .icon {
  color: var(--accent);
  margin-bottom: 0.2rem;
}

.drop-zone strong {
  color: var(--text);
  font-size: 1rem;
}

.drop-zone.refused {
  border-color: var(--border-strong);
  background: color-mix(in srgb, var(--surface-muted) 94%, transparent);
}

.drop-zone.refused > .icon {
  color: var(--text-faint);
}

.drop-targets {
  display: flex;
  flex-direction: column;
  gap: 0.45rem;
  width: 100%;
  max-width: 240px;
  margin: 0.5rem 0 0.2rem;
}

.drop-target {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  padding: 0.75rem 0.9rem;
  border: 1.5px solid var(--border-strong);
  border-radius: var(--radius);
  background: var(--surface);
  color: var(--text);
  font-weight: 550;
  transition: border-color 0.1s, background 0.1s, box-shadow 0.1s;
}

/* So crossing the icon doesn't count as leaving the target. */
.drop-target > * {
  pointer-events: none;
}

.drop-target.hot {
  border-color: var(--accent);
  background: var(--accent-soft);
  box-shadow: 0 0 0 3px var(--accent-ring);
}

@keyframes drop-in {
  from {
    opacity: 0;
    transform: scale(0.985);
  }
}

@media (prefers-reduced-motion: reduce) {
  .drop-zone {
    animation: none;
  }
}

.upload-note .alert-body {
  flex: 1;
}

.upload-note .progress {
  margin-top: 0.4rem;
}

.list-empty {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 0.35rem;
  padding: 2rem 1.5rem;
  text-align: center;
  color: var(--text-muted);
  font-size: 0.85rem;
}

.list-empty .icon {
  color: var(--success);
  margin-bottom: 0.3rem;
}

.list-empty strong {
  color: var(--text);
  font-size: 1rem;
}

.list {
  flex: 1;
  overflow-y: auto;
  padding: 0 0.4rem 0.6rem;
  outline: none;
}

.group {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin: 0.7rem 0.5rem 0.3rem;
  font-size: 0.72rem;
  font-weight: 650;
  text-transform: uppercase;
  letter-spacing: 0.05em;
  color: var(--text-faint);
}

.group-end {
  display: inline-flex;
  align-items: center;
  gap: 0.35rem;
}

.group-action {
  margin: -0.3rem 0;
}

.row {
  display: flex;
  align-items: flex-start;
  gap: 0.65rem;
  width: 100%;
  padding: 0.55rem 0.55rem;
  border: 0;
  border-radius: var(--radius);
  background: none;
  color: var(--text);
  text-align: left;
  cursor: pointer;
  user-select: none; /* Shift-click selects rows, not text */
}

.row:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: -2px;
}

/* The checkbox shows on hover, and on every row once one is checked (and
   always on touch screens, which have no hover). */
.row-check {
  flex: none;
  display: none;
  width: 16px;
  height: 16px;
  margin: 17px 0 0;
  accent-color: var(--accent);
  cursor: pointer;
}

.row:hover .row-check,
.row:focus-within .row-check,
.list.checking .row-check {
  display: block;
}

@media (pointer: coarse) {
  .row-check {
    display: block;
  }
}

.row.checked {
  background: var(--accent-soft);
}

.row:hover {
  background: var(--surface-muted);
}

.row.selected {
  background: var(--accent-soft);
  box-shadow: inset 3px 0 0 var(--accent);
}

.thumb {
  position: relative;
  flex: none;
  width: 38px;
  height: 50px;
  border-radius: 4px;
  border: 1px solid var(--border);
  background: var(--surface-muted);
  overflow: hidden;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-faint);
}

.thumb img {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: cover;
  object-position: top;
  background: #fff;
}

.row-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 0.15rem;
}

.row-title {
  font-size: 0.86rem;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.row-title.mono {
  font-weight: 500;
}

.row-sub {
  display: flex;
  align-items: center;
  gap: 0.3rem;
  font-size: 0.78rem;
  color: var(--text-muted);
  overflow: hidden;
  white-space: nowrap;
}

.row-sub :deep(.archive-path) {
  flex-wrap: nowrap;
  overflow: hidden;
}

.row-sub :deep(.rest) {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.row-sub.err {
  color: var(--danger);
}

.row-sub .spinner {
  width: 11px;
  height: 11px;
  border-width: 1.5px;
}

.row-progress {
  height: 3px;
  margin-top: 0.3rem;
}

.row-meta {
  flex: none;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 0.3rem;
  font-size: 0.72rem;
}

.row-age {
  line-height: 24px;
}

/* Delete takes the place of the age when the row is pointed at or shown. */
.row-del {
  display: none;
  color: var(--text-muted);
}

.row:hover .row-del,
.row:focus-within .row-del,
.row.selected .row-del {
  display: inline-flex;
}

.row:hover .row-age,
.row:focus-within .row-age,
.row.selected:has(.row-del) .row-age {
  display: none;
}

.row-del:hover:not(:disabled) {
  color: var(--danger);
}

.check-tag {
  padding: 0.02rem 0.4rem;
  border-radius: 999px;
  background: var(--warning-soft);
  color: var(--warning);
  font-weight: 650;
}

.list-foot {
  display: flex;
  align-items: center;
  gap: 0.9rem;
  padding: 0.55rem 0.9rem;
  border-top: 1px solid var(--border);
  font-size: 0.72rem;
}

.list-foot > span,
.foot-link {
  white-space: nowrap;
}

.foot-link {
  margin-left: auto;
  font-size: 0.78rem;
}

/* --- document --- */

.doc-pane {
  min-width: 0;
  min-height: 0;
  background: var(--surface-sunken);
  display: flex;
}

.doc-frame {
  flex: 1;
  border: 0;
  width: 100%;
  height: 100%;
}

.doc-empty {
  margin: auto;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 0.6rem;
  font-size: 0.9rem;
}

/* --- decision --- */

.mobile-preview {
  display: none;
  width: 100%;
  margin: 0 0 1rem;
  padding: 0;
  border: 1px solid var(--border);
  border-radius: var(--radius);
  background: none;
  font: inherit;
  text-align: inherit;
  cursor: pointer;
}

.modal-doc {
  flex: 1;
  min-height: 0;
  display: flex;
  overflow: hidden;
  border-radius: 0 0 var(--radius-lg) var(--radius-lg);
}

.modal-doc .modal-frame {
  border-radius: 0;
}

.modal-pages {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  border-radius: 0 0 var(--radius-lg) var(--radius-lg);
}

.panel-pane {
  min-height: 0;
  overflow-y: auto;
  padding: 1.1rem 1.3rem 2rem;
  border-left: 1px solid var(--border);
  background: var(--surface);
}

.panel-top {
  display: none;
  justify-content: space-between;
  margin-bottom: 0.8rem;
}

.panel-empty {
  padding: 3rem 0;
  text-align: center;
}

.state-view {
  display: flex;
  flex-direction: column;
  gap: 0.7rem;
}

.state-view h2 {
  font-size: 1.1rem;
}

.state-view p {
  margin: 0;
  overflow-wrap: anywhere;
}

.cap {
  text-transform: capitalize;
}

.small {
  font-size: 0.8rem;
}

.spinner.big {
  width: 24px;
  height: 24px;
  border-width: 3px;
}

.err-icon {
  color: var(--danger);
}

.err-msg {
  margin: 0;
  padding: 0.6rem 0.75rem;
  border-radius: var(--radius-sm);
  background: var(--danger-soft);
  border: 1px solid var(--danger-border);
  font-family: var(--font-mono);
  font-size: 0.78rem;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.state-actions {
  display: flex;
  gap: 0.5rem;
  margin-top: 0.3rem;
}

.live summary {
  cursor: pointer;
  font-size: 0.8rem;
  color: var(--text-muted);
}

.live pre {
  margin: 0.5rem 0 0;
  max-height: 260px;
  overflow-y: auto;
  padding: 0.6rem 0.7rem;
  border-radius: var(--radius-sm);
  background: var(--surface-muted);
  font-family: var(--font-mono);
  font-size: 0.75rem;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  color: var(--text-muted);
}

/* Not wide enough for the document column: it opens on demand. */
@media (max-width: 1280px) {
  .inbox {
    grid-template-columns: 320px minmax(0, 1fr);
  }
  .doc-pane {
    display: none;
  }
  .panel-pane {
    border-left: 0;
  }
  .panel-top {
    display: flex;
    justify-content: flex-end;
  }
  .panel-top .back {
    display: none;
  }
  .panel-pane > :not(.panel-top) {
    max-width: 640px;
  }
}

/* A phone: the list, or the selected document. */
@media (max-width: 760px) {
  .inbox {
    grid-template-columns: 1fr;
  }
  .panel-pane {
    display: none;
    padding: 0.8rem 1rem 2rem;
  }
  .inbox.detail-open .list-pane {
    display: none;
  }
  .inbox.detail-open .panel-pane {
    display: block;
  }
  .panel-top {
    justify-content: space-between;
  }
  .panel-top .back {
    display: inline-flex;
  }
  .panel-top .show-doc {
    display: none;
  }
  .mobile-preview {
    display: block;
  }
  .modal-pages {
    border-radius: 0;
  }
  .list-foot .kbd,
  .list-foot > span {
    display: none;
  }
}
</style>
