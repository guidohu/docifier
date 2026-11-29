<script setup>
import { ref } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { login } from '../api.js'
import { authState, loggedIn } from '../authStore.js'
import Icon from '../components/Icon.vue'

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
    <!-- Nobody can log in yet: walk the administrator through the first user. -->
    <section v-if="authState.setup" class="card setup">
      <Icon name="rocket" :size="28" class="setup-icon" />
      <h1>Welcome — let's create your account</h1>
      <p class="lead">
        Docifier is running, but no user exists yet. Accounts are kept in the server's configuration, so this takes
        three short steps on the machine Docifier runs on.
      </p>
      <ol class="steps">
        <li>
          <strong>Create your user entry</strong>
          <span>Choose a username and password; you get one line to copy.</span>
          <RouterLink v-if="authState.passwordHelper" to="/password" class="btn btn-primary">Create user entry</RouterLink>
          <span v-else class="faint">
            The password page is turned off. Run <code>docker compose run --rm --no-deps docifier hash-password</code>.
          </span>
        </li>
        <li>
          <strong>Add it to <code>.env</code></strong>
          <span>As the <code>DOCIFIER_USERS=</code> line, next to <code>docker-compose.yml</code>.</span>
        </li>
        <li>
          <strong>Apply it</strong>
          <span>Run <code>docker compose up -d</code>, then come back here and log in.</span>
        </li>
      </ol>
    </section>

    <template v-else>
      <div class="login-head">
        <h1>Log in to Docifier</h1>
        <p>Your documents, filed where they belong.</p>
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

        <p v-if="error" class="alert alert-danger" role="alert"><Icon name="alert" /><span class="alert-body">{{ error }}</span></p>

        <button type="submit" class="btn btn-primary btn-lg" :disabled="busy">
          {{ busy ? 'Logging in…' : 'Log in' }}
        </button>
      </form>
      <p class="foot faint">Forgot your password? Ask the person who runs this server to set a new one.</p>
    </template>
  </div>
</template>

<style scoped>
.login {
  max-width: 400px;
  margin: 4rem auto 0;
}

.login-head {
  text-align: center;
  margin-bottom: 1.4rem;
}

.login-head p {
  margin: 0.3rem 0 0;
  color: var(--text-muted);
}

.form {
  padding: 1.5rem 1.6rem;
  display: flex;
  flex-direction: column;
  gap: 1rem;
}

.form .alert {
  margin: 0;
}

.foot {
  text-align: center;
  font-size: 0.8rem;
  margin-top: 1rem;
}

.setup {
  padding: 1.8rem 1.8rem 1.4rem;
}

.login:has(.setup) {
  max-width: 560px;
}

.setup-icon {
  color: var(--accent);
  margin-bottom: 0.6rem;
}

.setup h1 {
  font-size: 1.3rem;
}

.lead {
  color: var(--text-muted);
  margin: 0.5rem 0 1.2rem;
  font-size: 0.92rem;
}

.steps {
  margin: 0;
  padding: 0;
  list-style: none;
  counter-reset: step;
}

.steps li {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 0.25rem;
  padding: 0.85rem 0 0.85rem 2.6rem;
  border-top: 1px solid var(--border);
  font-size: 0.88rem;
  counter-increment: step;
}

.steps li::before {
  content: counter(step);
  position: absolute;
  left: 0;
  top: 0.8rem;
  width: 1.7rem;
  height: 1.7rem;
  border-radius: 50%;
  background: var(--accent-soft);
  color: var(--accent);
  font-weight: 700;
  display: flex;
  align-items: center;
  justify-content: center;
}

.steps li span {
  color: var(--text-muted);
}

.steps .btn {
  margin-top: 0.4rem;
}
</style>
