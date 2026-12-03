// Deleting pages from a document in the inbox, the same way from wherever
// it is offered (the page thumbnails beside the document, the page images
// on a phone): ask first, then say what happened.
import { deletePendingPages, retryPending } from './api.js'
import { confirmDialog, toast } from './ui.js'

// pages are 1-based; blank lists the pages that look empty. onSuggestAgain
// runs after the user asks for a new suggestion from the toast. Resolves to
// true once the pages are deleted.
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
  const message = one ? 'Page deleted.' : `${list.length} pages deleted.`
  const offerSuggest = !allBlank && item.kind === 'pending'
  toast(message, {
    tone: 'info',
    action: offerSuggest
      ? {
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
      : null,
  })
  return true
}
