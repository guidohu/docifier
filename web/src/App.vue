<script setup>
import { watch } from 'vue'
import { RouterLink, RouterView, useRoute, useRouter } from 'vue-router'
import { settingsState, refreshSettings, resetSettings } from './settingsStore.js'
import { authState, logOut } from './authStore.js'

const route = useRoute()
const router = useRouter()

// Load the user's own settings once they are logged in; forget them when
// they log out, so the next person to log in doesn't see them.
watch(
  () => authState.user,
  (user, previous) => {
    if (user) {
      refreshSettings()
    } else {
      resetSettings()
      // The session ended (log out, or the server dropped it): go to the login.
      if (previous && !route.meta.public) {
        router.push({ name: 'login', query: route.fullPath !== '/' ? { redirect: route.fullPath } : {} })
      }
    }
  },
  { immediate: true },
)

async function doLogout() {
  await logOut()
  router.push({ name: 'login' })
}
</script>

<template>
  <div class="shell">
    <header class="topbar">
      <!-- The same width on every page, so the logo and the account stay put;
           only the page content below gets wider where it needs to. -->
      <div class="topbar-inner">
        <div class="brand">
          <svg width="22" height="22" viewBox="0 0 32 32" aria-hidden="true">
            <rect width="32" height="32" rx="7" fill="var(--accent)" />
            <path d="M10 7h9l5 5v13a1 1 0 0 1-1 1H10a1 1 0 0 1-1-1V8a1 1 0 0 1 1-1z" fill="var(--surface)" />
            <path d="M12.5 17h7M12.5 20h7M12.5 23h4.5" stroke="var(--accent)" stroke-width="1.4" stroke-linecap="round" />
          </svg>
          <span>Docifier</span>
        </div>
        <nav v-if="authState.user">
          <RouterLink to="/" class="nav-link">Review queue</RouterLink>
          <RouterLink to="/archive" class="nav-link">Archive</RouterLink>
          <RouterLink to="/settings" class="nav-link">Settings</RouterLink>
        </nav>
        <div v-if="authState.user" class="account">
          <span class="username" :title="`Logged in as ${authState.user}`">{{ authState.user }}</span>
          <button type="button" class="btn btn-sm" @click="doLogout">Log out</button>
        </div>
      </div>
    </header>
    <main class="container" :class="{ wide: route.meta.wide }">
      <!-- The login and password pages need neither a login nor settings. -->
      <RouterView v-if="route.meta.public" />
      <!-- (Without folders the pages themselves say so and point to Settings.) -->
      <RouterView v-else-if="authState.user && settingsState.loaded" v-slot="{ Component }">
        <Transition name="fade" mode="out-in">
          <component :is="Component" />
        </Transition>
      </RouterView>
    </main>
  </div>
</template>

<style scoped>
.shell {
  min-height: 100vh;
}

.topbar {
  position: sticky;
  top: 0;
  z-index: 10;
  background: color-mix(in srgb, var(--surface) 88%, transparent);
  backdrop-filter: blur(10px);
  border-bottom: 1px solid var(--border);
}

.topbar-inner {
  max-width: 880px;
  margin: 0 auto;
  padding: 0.9rem 1.5rem;
  /* Brand left, nav centred, account right — whatever their widths. */
  display: grid;
  grid-template-columns: 1fr auto 1fr;
  align-items: center;
  gap: 1rem;
}

.account {
  grid-column: 3;
  justify-self: end;
  display: flex;
  align-items: center;
  gap: 0.6rem;
  min-width: 0;
}

.username {
  font-size: 0.85rem;
  color: var(--text-muted);
  max-width: 10rem;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.brand {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  font-weight: 700;
  font-size: 1.02rem;
  letter-spacing: -0.01em;
}

nav {
  display: flex;
  gap: 0.25rem;
}

.nav-link {
  white-space: nowrap;
  padding: 0.4rem 0.75rem;
  border-radius: var(--radius-sm);
  font-size: 0.88rem;
  font-weight: 560;
  color: var(--text-muted);
  text-decoration: none;
  transition: background 0.12s ease, color 0.12s ease;
}

.nav-link:hover {
  background: var(--surface-muted);
  color: var(--text);
}

.nav-link.router-link-active {
  background: var(--accent-soft);
  color: var(--accent);
}

/* On a phone: brand and account on top, the nav on a row of its own. */
@media (max-width: 640px) {
  .topbar-inner {
    grid-template-columns: 1fr auto;
    grid-template-areas:
      'brand account'
      'nav nav';
    row-gap: 0.55rem;
    padding: 0.7rem 1rem;
  }

  .brand {
    grid-area: brand;
  }

  nav {
    grid-area: nav;
    justify-content: center;
  }

  .account {
    grid-area: account;
  }
}

main.container {
  padding-top: 2rem;
}

main.container.wide {
  max-width: 1500px;
}
</style>
