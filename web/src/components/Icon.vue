<script setup>
// The app's icons: simple line drawings in the current text colour, so they
// sit quietly next to text in both themes (no emoji).
defineProps({
  name: { type: String, required: true },
  size: { type: [Number, String], default: 16 },
  // For the spinner: turn (while something is actually happening).
  spin: { type: Boolean, default: false },
})
</script>

<template>
  <svg
    class="icon"
    :class="{ spin }"
    :width="size"
    :height="size"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="1.75"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
    focusable="false"
  >
    <template v-if="name === 'folder'">
      <path d="M3.5 7.5a2 2 0 0 1 2-2h3.6l2 2.2h7.4a2 2 0 0 1 2 2v7.8a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2z" />
    </template>
    <template v-else-if="name === 'file'">
      <path d="M13.5 3.5H7.5a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2h9a2 2 0 0 0 2-2V8.5z" />
      <path d="M13.5 3.5v5h5" />
    </template>
    <template v-else-if="name === 'archive'">
      <rect x="3.5" y="4.5" width="17" height="4.5" rx="1" />
      <path d="M5.5 9v9a2 2 0 0 0 2 2h9a2 2 0 0 0 2-2V9" />
      <path d="M10 13h4" />
    </template>
    <template v-else-if="name === 'up'">
      <path d="M12 19V5" />
      <path d="m6 11 6-6 6 6" />
    </template>
    <template v-else-if="name === 'chevron'">
      <path d="m9.5 6 6 6-6 6" />
    </template>
    <template v-else-if="name === 'check'">
      <path d="m5 12.5 4.5 4.5L19 7.5" stroke-width="2.4" />
    </template>
    <template v-else-if="name === 'spinner'">
      <circle cx="12" cy="12" r="7.5" stroke-width="2.4" opacity="0.25" />
      <path d="M19.5 12A7.5 7.5 0 0 0 12 4.5" stroke-width="2.4" />
    </template>
    <template v-else-if="name === 'chart'">
      <path d="M4.5 19.5h15" />
      <path d="M7.5 16v-5" />
      <path d="M12 16V6.5" />
      <path d="M16.5 16v-3.5" />
    </template>
    <template v-else-if="name === 'dot'">
      <circle cx="12" cy="12" r="4.5" fill="currentColor" stroke="none" />
    </template>
  </svg>
</template>

<style scoped>
.icon {
  flex: none;
  display: inline-block;
  vertical-align: -0.15em;
}

.spin {
  animation: spin 0.9s linear infinite;
}

@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}

@media (prefers-reduced-motion: reduce) {
  .spin {
    animation: none;
  }
}
</style>
