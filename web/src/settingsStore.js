import { reactive } from 'vue'
import { fetchSettings } from './api.js'

// Small shared reactive store (not a full Pinia setup — this app only has
// two pieces of cross-view state). App.vue uses `loaded`/`configured` to
// decide whether to show the setup wizard; SettingsPage.vue reads/writes
// the rest. These are the logged-in user's own settings.
const empty = () => ({
  loaded: false,
  configured: false,
  // The user's folders, in order: [{ kind: 'local' | 'owncloud' | 'smb', path, name, smb? }].
  // For an SMB folder, path is its login and smb says how a scanner reaches it.
  uploads: [],
  archives: [],
  owncloud: { url: '', username: '', passwordSet: false },
  problem: '',
  // What is still missing before anything gets processed (no upload or no archive folder).
  warning: '',
  localRoot: '',
  models: { ollamaHost: '', ocrHost: '', visionModel: '', embedModel: '' },
  // Whether upload folders can be SMB scanner folders on this server.
  smbEnabled: false,
  // Whether scans arriving in the inbox get an invisible OCR text layer
  // written into the file (changed with saveTextLayer, not saveSettings).
  textLayer: false,
  error: '',
})

export const settingsState = reactive(empty())

export function applySettings(s) {
  Object.assign(settingsState, empty(), s, { loaded: true, error: '' })
  settingsState.uploads = settingsState.uploads ?? []
  settingsState.archives = settingsState.archives ?? []
}

export function resetSettings() {
  Object.assign(settingsState, empty())
}

export async function refreshSettings() {
  try {
    applySettings(await fetchSettings())
  } catch (e) {
    settingsState.error = e.message || 'Failed to load settings.'
    settingsState.loaded = true
  }
  return settingsState
}
