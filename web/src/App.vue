<script setup>
import { onMounted } from 'vue'
import { RouterLink, RouterView, useRoute } from 'vue-router'
import SettingsPage from './views/SettingsPage.vue'
import { settingsState, refreshSettings } from './settingsStore.js'

const route = useRoute()

onMounted(refreshSettings)
</script>

<template>
  <div class="shell">
    <header class="topbar">
      <div class="topbar-inner" :class="{ wide: route.meta.wide }">
        <div class="brand">
          <svg width="22" height="22" viewBox="0 0 32 32" aria-hidden="true">
            <rect width="32" height="32" rx="7" fill="var(--accent)" />
            <path d="M10 7h9l5 5v13a1 1 0 0 1-1 1H10a1 1 0 0 1-1-1V8a1 1 0 0 1 1-1z" fill="var(--surface)" />
            <path d="M12.5 17h7M12.5 20h7M12.5 23h4.5" stroke="var(--accent)" stroke-width="1.4" stroke-linecap="round" />
          </svg>
          <span>Docifier</span>
        </div>
        <nav v-if="settingsState.configured">
          <RouterLink to="/" class="nav-link">Review queue</RouterLink>
          <RouterLink to="/archive" class="nav-link">Archive</RouterLink>
          <RouterLink to="/settings" class="nav-link">Settings</RouterLink>
        </nav>
      </div>
    </header>
    <main class="container" :class="{ wide: route.meta.wide }">
      <!-- Not configured yet (no upload/archive folder set): show the
           setup wizard full-screen regardless of the URL, until the
           required settings are saved. -->
      <SettingsPage v-if="settingsState.loaded && !settingsState.configured" />
      <RouterView v-else-if="settingsState.loaded" v-slot="{ Component }">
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
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.topbar-inner.wide {
  max-width: 1500px;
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

.nav-link.router-link-exact-active {
  background: var(--accent-soft);
  color: var(--accent);
}

main.container {
  padding-top: 2rem;
}

main.container.wide {
  max-width: 1500px;
}
</style>
