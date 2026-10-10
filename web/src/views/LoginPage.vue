<script setup>
import { ref } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { login } from '../api.js'
import { authState, loggedIn } from '../authStore.js'

const route = useRoute()
const router = useRouter()

const username = ref('')
const password = ref('')
const busy = ref(false)
const error = ref('')

async function submit() {
  busy.value = true
  error.value = ''
  try {
    const res = await login(username.value.trim(), password.value)
    loggedIn(res.username)
    password.value = ''
    // Only ever go to a page of this app after logging in.
    const target = typeof route.query.redirect === 'string' && route.query.redirect.startsWith('/') && !route.query.redirect.startsWith('//')
      ? route.query.redirect
      : '/'
    router.replace(target)
  } catch (e) {
    error.value = e.message || 'Login failed.'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="login">
    <h1>Log in</h1>

    <div v-if="authState.setup" class="card notice">
      <strong>No users are configured yet.</strong>
      <p>
        Nobody can log in until the administrator adds a user to the configuration file or to
        <code>DOCIFIER_USERS</code>.
        <template v-if="authState.passwordHelper">
          The <RouterLink to="/password">password page</RouterLink> creates the hash to put there.
        </template>
      </p>
    </div>

    <form class="card form" @submit.prevent="submit">
      <div class="field">
        <label for="username">Username</label>
        <input id="username" v-model="username" type="text" autocomplete="username" autocapitalize="none" spellcheck="false" required autofocus />
      </div>
      <div class="field">
        <label for="password">Password</label>
        <input id="password" v-model="password" type="password" autocomplete="current-password" required />
      </div>

      <p v-if="error" class="error-text">{{ error }}</p>

      <button type="submit" class="btn btn-primary" :disabled="busy || authState.setup">
        {{ busy ? 'Logging in…' : 'Log in' }}
      </button>
    </form>
  </div>
</template>

<style scoped>
.login {
  max-width: 380px;
  margin: 3rem auto 0;
}

h1 {
  margin-bottom: 1.2rem;
}

.notice {
  padding: 0.9rem 1.1rem;
  margin-bottom: 1rem;
  font-size: 0.88rem;
  background: var(--warning-soft);
}

.notice p {
  margin: 0.3rem 0 0;
  color: var(--text-muted);
}

.form {
  padding: 1.4rem 1.5rem;
  display: flex;
  flex-direction: column;
  gap: 1rem;
}

.field label {
  display: block;
  font-size: 0.9rem;
  font-weight: 650;
  margin-bottom: 0.3rem;
}

input[type='text'],
input[type='password'] {
  width: 100%;
  padding: 0.55rem 0.7rem;
  border-radius: var(--radius-sm);
  border: 1px solid var(--border);
  background: var(--surface);
  color: var(--text);
  font-size: 0.92rem;
}

input:focus {
  outline: none;
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft);
}

.error-text {
  color: var(--danger);
  font-size: 0.85rem;
  margin: 0;
}
</style>
