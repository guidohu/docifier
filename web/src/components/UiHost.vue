<script setup>
import { nextTick, ref, watch } from 'vue'
import Icon from './Icon.vue'
import { closeDialog, dismissToast, ui } from '../ui.js'

const confirmBtn = ref(null)
let returnFocus = null

watch(
  () => ui.dialog,
  async (d) => {
    if (d) {
      returnFocus = document.activeElement
      await nextTick()
      confirmBtn.value?.focus()
    } else if (returnFocus) {
      returnFocus.focus?.()
      returnFocus = null
    }
  },
)

async function runAction(t) {
  dismissToast(t.id)
  await t.action.run()
}

const toneIcon = { success: 'check-circle', error: 'alert', info: 'info' }
</script>

<template>
  <Teleport to="body">
    <div v-if="ui.dialog" class="modal-overlay" @click.self="closeDialog(false)">
      <div
        class="modal confirm"
        role="alertdialog"
        aria-modal="true"
        aria-labelledby="confirm-title"
        aria-describedby="confirm-message"
        @keydown.esc="closeDialog(false)"
      >
        <div class="modal-body">
          <h2 id="confirm-title">{{ ui.dialog.title }}</h2>
          <p v-if="ui.dialog.message" id="confirm-message">{{ ui.dialog.message }}</p>
          <ul v-if="ui.dialog.details.length">
            <li v-for="(d, i) in ui.dialog.details" :key="i">{{ d }}</li>
          </ul>
        </div>
        <div class="modal-footer">
          <button type="button" class="btn" @click="closeDialog(false)">{{ ui.dialog.cancelLabel }}</button>
          <button
            ref="confirmBtn"
            type="button"
            class="btn"
            :class="ui.dialog.danger ? 'btn-danger' : 'btn-primary'"
            @click="closeDialog(true)"
          >{{ ui.dialog.confirmLabel }}</button>
        </div>
      </div>
    </div>

    <div class="toasts" role="status" aria-live="polite">
      <TransitionGroup name="toast">
        <div v-for="t in ui.toasts" :key="t.id" class="toast" :class="'toast-' + t.tone">
          <Icon :name="toneIcon[t.tone] ?? 'info'" :size="18" />
          <span class="toast-msg">{{ t.message }}</span>
          <button v-if="t.action" type="button" class="toast-action" @click="runAction(t)">{{ t.action.label }}</button>
          <button type="button" class="toast-close" aria-label="Dismiss" @click="dismissToast(t.id)">
            <Icon name="x" :size="14" />
          </button>
        </div>
      </TransitionGroup>
    </div>
  </Teleport>
</template>

<style scoped>
.confirm {
  width: min(460px, 100%);
}

.confirm h2 {
  font-size: 1.05rem;
  margin-bottom: 0.5rem;
}

.confirm p {
  margin: 0;
  color: var(--text-muted);
  font-size: 0.9rem;
}

.confirm ul {
  margin: 0.7rem 0 0;
  padding-left: 1.2rem;
  color: var(--text-muted);
  font-size: 0.88rem;
}

.confirm li + li {
  margin-top: 0.25rem;
}

.confirm .modal-footer {
  border-top: 0;
  padding-top: 0;
}

.toasts {
  position: fixed;
  left: 50%;
  bottom: 1.2rem;
  transform: translateX(-50%);
  z-index: 200;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 0.5rem;
  width: min(560px, calc(100vw - 2rem));
  pointer-events: none;
}

.toast {
  pointer-events: auto;
  display: flex;
  align-items: center;
  gap: 0.65rem;
  width: 100%;
  padding: 0.65rem 0.7rem 0.65rem 0.9rem;
  border-radius: var(--radius);
  background: #1d2129;
  color: #f1f3f6;
  box-shadow: var(--shadow-lg);
  font-size: 0.875rem;
}

.toast-success .icon {
  color: #5fd08f;
}

.toast-error .icon {
  color: #f2837d;
}

.toast-info .icon {
  color: #86a8f4;
}

.toast-msg {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}

.toast-action {
  flex: none;
  border: 0;
  background: none;
  color: #9db8ff;
  font-weight: 650;
  cursor: pointer;
  padding: 0.2rem 0.4rem;
  border-radius: 4px;
}

.toast-action:hover {
  background: rgba(255, 255, 255, 0.08);
}

.toast-close {
  flex: none;
  display: inline-flex;
  border: 0;
  background: none;
  color: #a2a9b4;
  cursor: pointer;
  padding: 0.25rem;
  border-radius: 4px;
}

.toast-close:hover {
  background: rgba(255, 255, 255, 0.08);
}

.toast-enter-active,
.toast-leave-active {
  transition: opacity 0.18s ease, transform 0.18s ease;
}

.toast-enter-from,
.toast-leave-to {
  opacity: 0;
  transform: translateY(8px);
}
</style>
