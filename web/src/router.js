import { createRouter, createWebHistory } from 'vue-router'
import ReviewQueue from './views/ReviewQueue.vue'
import ArchivePage from './views/ArchivePage.vue'
import SettingsPage from './views/SettingsPage.vue'

export default createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', name: 'queue', component: ReviewQueue, meta: { wide: true } },
    { path: '/archive', name: 'archive', component: ArchivePage },
    { path: '/settings', name: 'settings', component: SettingsPage },
  ],
})
