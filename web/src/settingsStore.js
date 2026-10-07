import { reactive } from 'vue'
import { fetchSettings } from './api.js'

// Small shared reactive store (not a full Pinia setup — this app only has
// one piece of cross-view state). App.vue uses `loaded`/`configured` to
// decide whether to show the setup wizard; SettingsPage.vue reads/writes
// the rest and calls refresh() after saving.
export const settingsState = reactive({
  loaded: false,
  configured: false,
  uploadDir: '',
  archiveDir: '',
  ollamaHost: '',
  ocrHost: '',
  visionModel: '',
  embedModel: '',
  error: '',
})

export async function refreshSettings() {
  try {
    const s = await fetchSettings()
    Object.assign(settingsState, s, { loaded: true, error: '' })
  } catch (e) {
    settingsState.error = e.message || 'Failed to load settings.'
    settingsState.loaded = true
  }
  return settingsState
}
