import { reactive } from 'vue'
import { fetchAuthStatus, fetchMe, logout as apiLogout, setUnauthorizedHandler } from './api.js'

// Who is logged in. `checked` is false until the first look at the server,
// so the router can wait for it before deciding where to send the user.
export const authState = reactive({
  checked: false,
  user: null,
  // The server has no users configured yet: nobody can log in until the
  // administrator adds one (the /password page helps with that).
  setup: false,
  passwordHelper: true,
})

export async function checkAuth() {
  try {
    const status = await fetchAuthStatus()
    authState.setup = !!status.setup
    authState.passwordHelper = status.passwordHelper !== false
  } catch {
    // Server unreachable: stay logged out; the login page will show errors.
  }
  try {
    const me = await fetchMe()
    authState.user = me.username
  } catch {
    authState.user = null
  }
  authState.checked = true
}

export function loggedIn(username) {
  authState.user = username
  authState.checked = true
}

export async function logOut() {
  try {
    await apiLogout()
  } finally {
    authState.user = null
  }
}

// Any API call answered with 401 means the session is gone.
setUnauthorizedHandler(() => {
  authState.user = null
})
