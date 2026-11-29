import { createRouter, createWebHistory } from 'vue-router'
import ReviewQueue from './views/ReviewQueue.vue'
import ArchivePage from './views/ArchivePage.vue'
import SettingsPage from './views/SettingsPage.vue'
import LoginPage from './views/LoginPage.vue'
import PasswordHelper from './views/PasswordHelper.vue'
import { authState, checkAuth } from './authStore.js'

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', name: 'queue', component: ReviewQueue, meta: { wide: true } },
    { path: '/archive', name: 'archive', component: ArchivePage },
    { path: '/settings/:section?', name: 'settings', component: SettingsPage },
    { path: '/login', name: 'login', component: LoginPage, meta: { public: true } },
    { path: '/password', name: 'password', component: PasswordHelper, meta: { public: true } },
  ],
})

// Everything but the login and password-helper pages needs a login.
router.beforeEach(async (to) => {
  if (!authState.checked) await checkAuth()
  if (to.meta.public) {
    if (to.name === 'login' && authState.user) return { name: 'queue' }
    return true
  }
  if (!authState.user) {
    return { name: 'login', query: to.fullPath !== '/' ? { redirect: to.fullPath } : {} }
  }
  return true
})

export default router
