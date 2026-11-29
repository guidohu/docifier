// App-wide feedback: a confirmation dialog (instead of the browser's own
// window.confirm, which looks foreign and can't explain much) and toasts,
// short notes at the bottom of the screen with an optional action such as
// Undo. Rendered by UiHost.vue.
import { reactive } from 'vue'

export const ui = reactive({
  dialog: null, // { title, message, details, confirmLabel, danger, resolve }
  toasts: [], // { id, message, tone, action: { label, run }, timer }
})

// Resolves to true when the user confirms, false otherwise.
export function confirmDialog({ title, message = '', details = [], confirmLabel = 'Continue', cancelLabel = 'Cancel', danger = false }) {
  if (ui.dialog) ui.dialog.resolve(false)
  return new Promise((resolve) => {
    ui.dialog = { title, message, details, confirmLabel, cancelLabel, danger, resolve }
  })
}

export function closeDialog(result) {
  const d = ui.dialog
  ui.dialog = null
  d?.resolve(result)
}

let nextId = 1

// tone: 'info' | 'success' | 'error'. A toast with an action stays a bit
// longer, so there is time to use it.
export function toast(message, { tone = 'info', action = null, timeout } = {}) {
  const id = nextId++
  const ms = timeout ?? (action ? 8000 : tone === 'error' ? 7000 : 4000)
  const t = { id, message, tone, action }
  ui.toasts.push(t)
  // Keep at most three on screen.
  while (ui.toasts.length > 3) ui.toasts.shift()
  t.timer = setTimeout(() => dismissToast(id), ms)
  return id
}

export function dismissToast(id) {
  const i = ui.toasts.findIndex((t) => t.id === id)
  if (i >= 0) {
    clearTimeout(ui.toasts[i].timer)
    ui.toasts.splice(i, 1)
  }
}
