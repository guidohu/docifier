<script setup>
import { computed, onUnmounted, ref, watch, watchEffect } from 'vue'
import { RouterLink, RouterView, useRoute, useRouter } from 'vue-router'
import { settingsState, refreshSettings, resetSettings } from './settingsStore.js'
import { authState, logOut } from './authStore.js'
import { startStatus, statusState, stopStatus } from './statusStore.js'
import Icon from './components/Icon.vue'
import StatusIndicator from './components/StatusIndicator.vue'
import UiHost from './components/UiHost.vue'

const route = useRoute()
const router = useRouter()

// Load the user's own settings once they are logged in; forget them when
// they log out, so the next person to log in doesn't see them.
watch(
  () => authState.user,
  (user, previous) => {
    if (user) {
      refreshSettings()
      startStatus()
    } else {
      resetSettings()
      stopStatus()
      // The session ended (log out, or the server dropped it): go to the login.
      if (previous && !route.meta.public) {
        router.push({ name: 'login', query: route.fullPath !== '/' ? { redirect: route.fullPath } : {} })
      }
    }
  },
  { immediate: true },
)

const inboxCount = computed(() => statusState.inbox.pending)

// The tab title says how much is waiting, like a mail client.
watchEffect(() => {
  const page = route.meta.title ?? ''
  const count = authState.user && inboxCount.value ? `(${inboxCount.value}) ` : ''
  document.title = page ? `${count}${page} · Docifier` : 'Docifier'
})

const menuOpen = ref(false)
const menu = ref(null)
function onDocClick(e) {
  if (menu.value && !menu.value.contains(e.target)) menuOpen.value = false
}
watch(menuOpen, (o) => {
  if (o) document.addEventListener('mousedown', onDocClick)
  else document.removeEventListener('mousedown', onDocClick)
})
onUnmounted(() => document.removeEventListener('mousedown', onDocClick))

async function doLogout() {
  menuOpen.value = false
  await logOut()
  router.push({ name: 'login' })
}

const initial = computed(() => (authState.user ?? '?').charAt(0).toUpperCase())
</script>

<template>
  <div class="shell" :class="{ 'app-layout': route.meta.app }">
    <header class="topbar">
      <div class="topbar-inner">
        <RouterLink :to="authState.user ? '/' : '/login'" class="brand" aria-label="Docifier home">
          <svg width="24" height="24" viewBox="0 0 32 32" aria-hidden="true">
            <rect width="32" height="32" rx="8" fill="var(--accent)" />
            <path d="M10 7h9l5 5v13a1 1 0 0 1-1 1H10a1 1 0 0 1-1-1V8a1 1 0 0 1 1-1z" fill="#fff" />
            <path d="M12.5 17h7M12.5 20h7M12.5 23h4.5" stroke="var(--accent)" stroke-width="1.4" stroke-linecap="round" />
          </svg>
          <span>Docifier</span>
        </RouterLink>

        <nav v-if="authState.user" class="nav" aria-label="Main">
          <RouterLink to="/" class="nav-link" :class="{ active: route.name === 'inbox' }">
            <Icon name="inbox" :size="17" />
            <span class="nav-label">Inbox</span>
            <span v-if="inboxCount" class="count-badge strong" :aria-label="`${inboxCount} to review`">{{ inboxCount }}</span>
          </RouterLink>
          <RouterLink to="/archive" class="nav-link" :class="{ active: route.name === 'archive' }">
            <Icon name="archive" :size="17" />
            <span class="nav-label">Archives</span>
          </RouterLink>
          <RouterLink to="/settings" class="nav-link" :class="{ active: route.name === 'settings' }">
            <Icon name="settings" :size="17" />
            <span class="nav-label">Settings</span>
          </RouterLink>
        </nav>

        <div v-if="authState.user" class="right">
          <StatusIndicator />
          <div ref="menu" class="account" @keydown.esc="menuOpen = false">
            <button
              type="button"
              class="avatar-btn"
              :aria-expanded="menuOpen"
              aria-haspopup="menu"
              :aria-label="`Account: ${authState.user}`"
              @click="menuOpen = !menuOpen"
            >
              <span class="avatar">{{ initial }}</span>
              <Icon name="chevron-down" :size="14" />
            </button>
            <div v-if="menuOpen" class="menu card" role="menu">
              <div class="menu-head">
                <span class="faint">Signed in as</span>
                <strong>{{ authState.user }}</strong>
              </div>
              <button type="button" role="menuitem" class="menu-item" @click="doLogout">
                <Icon name="logout" /> Log out
              </button>
            </div>
          </div>
        </div>
      </div>
    </header>

    <main :class="route.meta.app ? 'app-main' : ['container', route.meta.width ?? '']">
      <!-- The login and password pages need neither a login nor settings. -->
      <RouterView v-if="route.meta.public" />
      <RouterView v-else-if="authState.user && settingsState.loaded" v-slot="{ Component }">
        <Transition name="fade" mode="out-in">
          <component :is="Component" />
        </Transition>
      </RouterView>
    </main>

    <UiHost />
  </div>
</template>

<style scoped>
.shell {
  min-height: 100vh;
}

.topbar {
  position: sticky;
  top: 0;
  z-index: 20;
  height: var(--header-h);
  background: color-mix(in srgb, var(--surface) 92%, transparent);
  backdrop-filter: blur(10px);
  border-bottom: 1px solid var(--border);
}

.topbar-inner {
  height: 100%;
  margin: 0 auto;
  padding: 0 1.25rem;
  display: flex;
  align-items: center;
  gap: 1.5rem;
}

.brand {
  display: flex;
  align-items: center;
  gap: 0.55rem;
  font-weight: 700;
  font-size: 1.05rem;
  letter-spacing: -0.015em;
  color: var(--text);
  text-decoration: none;
}

.nav {
  display: flex;
  gap: 0.15rem;
  height: 100%;
}

.nav-link {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 0.45rem;
  padding: 0 0.75rem;
  font-size: 0.9rem;
  font-weight: 560;
  color: var(--text-muted);
  text-decoration: none;
}

.nav-link::after {
  content: '';
  position: absolute;
  left: 0.5rem;
  right: 0.5rem;
  bottom: -1px;
  height: 2px;
  border-radius: 2px;
  background: transparent;
}

.nav-link:hover {
  color: var(--text);
}

.nav-link.active {
  color: var(--text);
}

.nav-link.active::after {
  background: var(--accent);
}

.nav-link.active .icon {
  color: var(--accent);
}

.right {
  margin-left: auto;
  display: flex;
  align-items: center;
  gap: 0.6rem;
}

.account {
  position: relative;
}

.avatar-btn {
  display: inline-flex;
  align-items: center;
  gap: 0.25rem;
  padding: 0.2rem 0.3rem 0.2rem 0.2rem;
  border: 1px solid transparent;
  border-radius: 999px;
  background: none;
  color: var(--text-muted);
  cursor: pointer;
}

.avatar-btn:hover {
  border-color: var(--border);
}

.avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 1.85rem;
  height: 1.85rem;
  border-radius: 50%;
  background: var(--accent-soft);
  color: var(--accent);
  font-weight: 700;
  font-size: 0.85rem;
}

.menu {
  position: absolute;
  right: 0;
  top: calc(100% + 8px);
  min-width: 200px;
  padding: 0.35rem;
  box-shadow: var(--shadow-lg);
  z-index: 50;
}

.menu-head {
  display: flex;
  flex-direction: column;
  padding: 0.45rem 0.6rem 0.55rem;
  border-bottom: 1px solid var(--border);
  margin-bottom: 0.3rem;
  font-size: 0.85rem;
}

.menu-head .faint {
  font-size: 0.75rem;
}

.menu-item {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  width: 100%;
  padding: 0.45rem 0.6rem;
  border: 0;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--text);
  font-size: 0.875rem;
  text-align: left;
  cursor: pointer;
}

.menu-item:hover {
  background: var(--surface-muted);
}

main.container {
  padding-top: 2rem;
}

main.container.wide {
  max-width: 1180px;
}

main.container.narrow {
  max-width: 760px;
}

/* The inbox fills the window below the header, like a mail client. */
.app-main {
  height: calc(100vh - var(--header-h));
}

@media (max-width: 720px) {
  .topbar-inner {
    gap: 0.6rem;
    padding: 0 0.75rem;
  }
  .brand span {
    display: none;
  }
  .nav-link {
    padding: 0 0.55rem;
  }
  .nav-label {
    display: none;
  }
}
</style>
