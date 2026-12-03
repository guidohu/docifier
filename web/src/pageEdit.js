// Changing the pages of a document in the inbox — deleting or turning them —
// the same way from wherever it is offered (the page thumbnails beside the
// document, the page images on a phone).
import { deletePendingPages, retryPending, rotatePendingPages } from './api.js'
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
