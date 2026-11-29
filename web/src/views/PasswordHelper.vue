<script setup>
import { computed, ref } from 'vue'
import { RouterLink } from 'vue-router'
import { hashPassword } from '../api.js'
import { authState } from '../authStore.js'

const password = ref('')
const repeat = ref('')
const username = ref('')
const hash = ref('')
const busy = ref(false)
const error = ref('')
const copied = ref('')

// The same rule the server applies to usernames in the configuration
// (internal/auth/users.go), so a line copied from here is always accepted.
const usernameRe = /^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$/

const mismatch = computed(() => repeat.value !== '' && repeat.value !== password.value)
const name = computed(() => username.value.trim())
const nameInvalid = computed(() => name.value !== '' && !usernameRe.test(name.value))
const canSubmit = computed(
  () => !busy.value && !mismatch.value && password.value !== '' && name.value !== '' && !nameInvalid.value,
)

// For a configuration file: a JSON entry of the "users" list.
const fileSnippet = computed(() =>
  JSON.stringify({ username: name.value, password_hash: hash.value }, null, 2),
)
// For DOCIFIER_USERS in a shell or an env file read as is.
const envSnippet = computed(() => `${name.value}:${hash.value}`)
// Docker Compose treats "$" as the start of a variable, so it needs doubling
// in a compose file or an .env file.
const composeSnippet = computed(() => `${name.value}:${hash.value.replaceAll('$', '$$$$')}`)
// The whole line for .env, ready to paste.
const composeLine = computed(() => `DOCIFIER_USERS=${composeSnippet.value}`)

async function submit() {
  if (!canSubmit.value) return
  busy.value = true
  error.value = ''
  hash.value = ''
  try {
    const res = await hashPassword(password.value)
    hash.value = res.hash
    // Don't keep the password around once it has been hashed.
    password.value = ''
    repeat.value = ''
  } catch (e) {
    error.value = e.message || 'Could not create the hash.'
  } finally {
    busy.value = false
  }
}

async function copy(key, text) {
  try {
    await navigator.clipboard.writeText(text)
    copied.value = key
    setTimeout(() => (copied.value = ''), 1500)
  } catch {
    // Clipboard access can be denied (e.g. plain http); the text is selectable.
  }
}
</script>

<template>
  <div class="helper">
    <h1>Create a user</h1>
    <p class="intro">
      Choose a username and password. You get one line to add to the server's configuration — Docifier
      never stores the password itself, only a secure hash of it.
    </p>

    <p class="alert alert-warning">
      The password is sent to this server to be hashed; it is not stored or logged. Only use this
      page over <strong>https</strong> or on <strong>localhost</strong>, or run
      <code>docifier hash-password</code> on the server instead.
    </p>

    <form class="card form" @submit.prevent="submit">
      <div class="field">
        <label for="un">Username</label>
        <input
          id="un"
          v-model="username"
          type="text"
          placeholder="alice"
          autocomplete="off"
          autocapitalize="off"
          spellcheck="false"
          required
          maxlength="64"
        />
        <p v-if="nameInvalid" class="error-text">
          Use letters, digits and <code>. _ @ -</code>, starting with a letter or digit (max 64 characters).
        </p>
      </div>
      <div class="field">
        <label for="pw">Password</label>
        <input id="pw" v-model="password" type="password" autocomplete="new-password" required maxlength="256" />
      </div>
      <div class="field">
        <label for="pw2">Repeat password</label>
        <input id="pw2" v-model="repeat" type="password" autocomplete="new-password" required maxlength="256" />
        <p v-if="mismatch" class="error-text">The passwords do not match.</p>
      </div>
      <p v-if="error" class="error-text">{{ error }}</p>
      <div>
        <button type="submit" class="btn btn-primary" :disabled="!canSubmit">
          {{ busy ? 'Creating…' : 'Create user entry' }}
        </button>
      </div>
    </form>

    <div v-if="hash" class="card result">
      <p v-if="nameInvalid" class="error-text">Fix the username above; the entries below would be refused.</p>

      <ol class="next-steps">
        <li>
          <strong>Put this line into the <code>.env</code> file</strong> next to <code>docker-compose.yml</code>
          (replace the empty <code>DOCIFIER_USERS=</code> line). For more people, add their entries to the same
          line, separated by <code>;</code>.
          <div class="copy-row">
            <pre>{{ composeLine }}</pre>
            <button type="button" class="btn btn-sm" @click="copy('compose', composeLine)">{{ copied === 'compose' ? 'Copied' : 'Copy' }}</button>
          </div>
        </li>
        <li>
          <strong>Apply it</strong> — run this in the same folder:
          <div class="copy-row">
            <pre>docker compose up -d</pre>
            <button type="button" class="btn btn-sm" @click="copy('up', 'docker compose up -d')">{{ copied === 'up' ? 'Copied' : 'Copy' }}</button>
          </div>
        </li>
        <li>
          <strong><RouterLink to="/login">Log in</RouterLink></strong> with the username and password you just chose.
        </li>
      </ol>

      <details class="other">
        <summary>Not using Docker Compose? Other formats</summary>
        <div class="snippet">
          <div class="snippet-head">
            <strong>Environment variable</strong>
            <button type="button" class="btn btn-sm" @click="copy('env', envSnippet)">{{ copied === 'env' ? 'Copied' : 'Copy' }}</button>
          </div>
          <p class="hint">
            For <code>DOCIFIER_USERS</code> outside Compose (single <code>$</code>). Put it in single quotes in a shell.
          </p>
          <pre>{{ envSnippet }}</pre>
        </div>

        <div class="snippet">
          <div class="snippet-head">
            <strong>Configuration file</strong>
            <button type="button" class="btn btn-sm" @click="copy('file', fileSnippet)">{{ copied === 'file' ? 'Copied' : 'Copy' }}</button>
          </div>
          <p class="hint">An entry for the <code>"users"</code> list in the JSON file given with <code>-config</code> or <code>DOCIFIER_CONFIG</code>.</p>
          <pre>{{ fileSnippet }}</pre>
        </div>

        <div class="snippet">
          <div class="snippet-head">
            <strong>The hash only</strong>
            <button type="button" class="btn btn-sm" @click="copy('hash', hash)">{{ copied === 'hash' ? 'Copied' : 'Copy' }}</button>
          </div>
          <pre>{{ hash }}</pre>
        </div>
      </details>
    </div>

    <p class="back">
      <RouterLink :to="authState.user ? '/' : '/login'">{{ authState.user ? 'Back to the Inbox' : 'Back to the login' }}</RouterLink>
    </p>
  </div>
</template>

<style scoped>
.helper {
  max-width: 640px;
  margin: 0 auto;
}

h1 {
  margin-bottom: 0.4rem;
}

.intro {
  color: var(--text-muted);
  margin: 0 0 1rem;
}

.warning {
  font-size: 0.85rem;
  color: var(--text-muted);
  background: var(--warning-soft);
  border-radius: var(--radius-sm);
  padding: 0.6rem 0.8rem;
  margin: 0 0 1.2rem;
}

.form,
.result {
  padding: 1.3rem 1.5rem;
  display: flex;
  flex-direction: column;
  gap: 1rem;
}

.result {
  margin-top: 1.2rem;
}

.next-steps {
  margin: 0;
  padding-left: 1.3rem;
  display: flex;
  flex-direction: column;
  gap: 1rem;
  font-size: 0.9rem;
}

.next-steps li::marker {
  font-weight: 700;
  color: var(--accent);
}

.copy-row {
  display: flex;
  align-items: flex-start;
  gap: 0.5rem;
  margin-top: 0.45rem;
}

.copy-row pre {
  flex: 1;
  min-width: 0;
  margin: 0;
}

.other summary {
  cursor: pointer;
  color: var(--text-muted);
  font-size: 0.85rem;
}

.other .snippet {
  margin-top: 0.9rem;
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

.snippet-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 0.3rem;
}

.hint {
  color: var(--text-muted);
  font-size: 0.82rem;
  margin: 0 0 0.4rem;
}

pre {
  margin: 0;
  padding: 0.7rem 0.8rem;
  background: var(--surface-muted);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 0.78rem;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  user-select: all;
}

.error-text {
  color: var(--danger);
  font-size: 0.85rem;
  margin: 0.3rem 0 0;
}

.back {
  margin-top: 1.4rem;
  font-size: 0.88rem;
}
</style>
