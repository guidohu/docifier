import { createRouter, createWebHistory } from 'vue-router'
import InboxPage from './views/InboxPage.vue'
import ArchivePage from './views/ArchivePage.vue'
import SettingsPage from './views/SettingsPage.vue'
import LoginPage from './views/LoginPage.vue'
import PasswordHelper from './views/PasswordHelper.vue'
import { authState, checkAuth } from './authStore.js'

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', name: 'inbox', component: InboxPage, meta: { title: 'Inbox', app: true } },
    { path: '/archive', name: 'archive', component: ArchivePage, meta: { title: 'Archives', width: 'wide' } },
    { path: '/archives', redirect: '/archive' },
    { path: '/settings/:section?', name: 'settings', component: SettingsPage, meta: { title: 'Settings' } },
    { path: '/login', name: 'login', component: LoginPage, meta: { public: true, title: 'Log in' } },
    { path: '/password', name: 'password', component: PasswordHelper, meta: { public: true, title: 'Create a user' } },
    // Old address of the inbox.
    { path: '/queue', redirect: '/' },
  ],
})

// Everything but the login and password-helper pages needs a login.
router.beforeEach(async (to) => {
  if (!authState.checked) await checkAuth()
  if (to.meta.public) {
    if (to.name === 'login' && authState.user) return { name: 'inbox' }
    return true
  }
  if (!authState.user) {
    return { name: 'login', query: to.fullPath !== '/' ? { redirect: to.fullPath } : {} }
  }
  return true
})

export default router
