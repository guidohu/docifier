// Changing the pages of a document in the inbox — deleting or turning them,
// or splitting the document in two — the same way from wherever it is
// offered (the page thumbnails beside the document, the page images on a
// phone).
import { deletePendingPages, retryPending, rotatePendingPages, splitPending } from './api.js'
import { confirmDialog, toast } from './ui.js'

// A toast action that asks for a new suggestion, for a document that has one
// (the change may matter for where it goes); null otherwise.
function suggestAgainAction(item, onSuggestAgain) {
  if (item.kind !== 'pending') return null
  return {
    label: 'Suggest again',
    run: async () => {
      try {
        await retryPending(item.id)
        onSuggestAgain?.()
      } catch (e) {
        toast(e.message || "Couldn't start it again.", { tone: 'error' })
      }
    },
  }
}

// Deletes pages, after asking. pages are 1-based; blank lists the pages that
// look empty. onSuggestAgain runs after the user asks for a new suggestion
// from the toast. Resolves to true once the pages are deleted.
export async function deletePages(item, pages, { blank = [], onSuggestAgain } = {}) {
  const list = [...new Set(pages)].sort((a, b) => a - b)
  if (!list.length) return false
  const allBlank = list.every((p) => blank.includes(p))
  const one = list.length === 1
  const title = one
    ? `Delete ${allBlank ? 'blank ' : ''}page ${list[0]}?`
    : `Delete ${list.length} ${allBlank ? 'blank ' : ''}pages?`
  const details = ["This can't be undone."]
  if (!allBlank) details.push('The suggestion stays as it is. If the page mattered for where it goes, use “Suggest again” afterwards.')
  const ok = await confirmDialog({
    title,
    message: `${one ? 'The page is' : `Pages ${list.join(', ')} are`} removed from the file in your inbox folder.`,
    details,
    confirmLabel: 'Delete',
    danger: true,
  })
  if (!ok) return false
  try {
    await deletePendingPages(item.id, list)
  } catch (e) {
    toast(e.message || "Couldn't delete the page.", { tone: 'error' })
    return false
  }
  toast(one ? 'Page deleted.' : `${list.length} pages deleted.`, {
    tone: 'info',
    action: allBlank ? null : suggestAgainAction(item, onSuggestAgain),
  })
  return true
}

// Turns pages (1-based) by degrees clockwise (-90: counterclockwise), at once:
// turning it back undoes it. A page that was sideways or upside down when it
// was read may have been read badly, so a document with a suggestion gets
// the offer to suggest again. Resolves to true once the pages are turned.
export async function rotatePages(item, pages, degrees, { onSuggestAgain } = {}) {
  const list = [...new Set(pages)].sort((a, b) => a - b)
  if (!list.length) return false
  try {
    await rotatePendingPages(item.id, list, degrees)
  } catch (e) {
    toast(e.message || "Couldn't turn the page.", { tone: 'error' })
    return false
  }
  const action = suggestAgainAction(item, onSuggestAgain)
  if (action) toast(list.length === 1 ? `Page ${list[0]} turned.` : `${list.length} pages turned.`, { tone: 'info', action })
  return true
}

function fileName(p) {
  return (p ?? '').split(/[\\/]/).pop()
}

// "Page 3" or "Pages 3–5", with the verb to match.
function pagesPhrase(from, to, one, many) {
  return from === to ? `Page ${from} ${one}` : `Pages ${from}–${to} ${many}`
}

// Cuts a document of count pages in two before page at (1-based), after
// asking: for a scan that holds more than one letter. The pages from there
// on become a new document next to it, and both get their own suggestion.
// Resolves to true once it is split.
export async function splitDocument(item, at, count) {
  if (at < 2 || at > count) return false
  const name = fileName(item.sourcePath)
  const ok = await confirmDialog({
    title: `Split into two documents before page ${at}?`,
    message: 'For a scan that holds more than one letter: each part is filed on its own.',
    details: [
      `${pagesPhrase(1, at - 1, 'stays', 'stay')} in ${name}.`,
      `${pagesPhrase(at, count, 'becomes', 'become')} a new document in the same inbox folder.`,
      'Both are read again and get their own suggestion.',
    ],
    confirmLabel: 'Split',
  })
  if (!ok) return false
  let res
  try {
    res = await splitPending(item.id, at)
  } catch (e) {
    toast(e.message || "Couldn't split the document.", { tone: 'error' })
    return false
  }
  toast(`Split into ${name} and ${fileName(res.path)}. Reading both…`, { tone: 'success' })
  return true
}
