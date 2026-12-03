<script setup>
// The app's icons: simple line drawings in the current text colour, so they
// sit quietly next to text in both themes (no emoji). 24×24 grid.
defineProps({
  name: { type: String, required: true },
  size: { type: [Number, String], default: 16 },
  // For the spinner: turn (while something is actually happening).
  spin: { type: Boolean, default: false },
})

// Each icon is a list of SVG path strings (stroked), except the few that are
// filled or use circles, which are handled in the template.
const paths = {
  folder: ['M3.5 7.5a2 2 0 0 1 2-2h3.6l2 2.2h7.4a2 2 0 0 1 2 2v7.8a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2z'],
  file: ['M13.5 3.5H7.5a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2h9a2 2 0 0 0 2-2V8.5z', 'M13.5 3.5v5h5'],
  archive: ['M3.5 4.5h17v4.5h-17z', 'M5.5 9v9a2 2 0 0 0 2 2h9a2 2 0 0 0 2-2V9', 'M10 13h4'],
  inbox: ['M3.5 13.5 6 5.5h12l2.5 8', 'M3.5 13.5v4a2 2 0 0 0 2 2h13a2 2 0 0 0 2-2v-4h-5a3.5 3.5 0 0 1-7 0z'],
  settings: [
    'M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z',
    'M19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.8-.3 1.7 1.7 0 0 0-1 1.5V21a2 2 0 1 1-4 0v-.1a1.7 1.7 0 0 0-1.1-1.5 1.7 1.7 0 0 0-1.8.3l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.7 1.7 0 0 0 .3-1.8 1.7 1.7 0 0 0-1.5-1H3a2 2 0 1 1 0-4h.1a1.7 1.7 0 0 0 1.5-1.1 1.7 1.7 0 0 0-.3-1.8l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.7 1.7 0 0 0 1.8.3H9a1.7 1.7 0 0 0 1-1.5V3a2 2 0 1 1 4 0v.1a1.7 1.7 0 0 0 1 1.5 1.7 1.7 0 0 0 1.8-.3l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.7 1.7 0 0 0-.3 1.8V9a1.7 1.7 0 0 0 1.5 1H21a2 2 0 1 1 0 4h-.1a1.7 1.7 0 0 0-1.5 1z',
  ],
  up: ['M12 19V5', 'm6 11 6-6 6 6'],
  chevron: ['m9.5 6 6 6-6 6'],
  'chevron-left': ['m14.5 6-6 6 6 6'],
  'chevron-down': ['m6 9.5 6 6 6-6'],
  check: ['m5 12.5 4.5 4.5L19 7.5'],
  x: ['M6 6l12 12', 'M18 6 6 18'],
  chart: ['M4.5 19.5h15', 'M7.5 16v-5', 'M12 16V6.5', 'M16.5 16v-3.5'],
  info: ['M12 11v5', 'M12 7.6v.1'],
  alert: ['M12 4 2.8 19.5h18.4z', 'M12 10v4.5', 'M12 17.2v.1'],
  search: ['m20 20-4.2-4.2', 'M10.5 17a6.5 6.5 0 1 0 0-13 6.5 6.5 0 0 0 0 13z'],
  external: ['M14 4.5h5.5V10', 'M19.5 4.5 11 13', 'M18 13.5v4a2 2 0 0 1-2 2H6.5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h4'],
  download: ['M12 4v11', 'm7 10.5 5 5 5-5', 'M4.5 19.5h15'],
  upload: ['M12 15.5v-11', 'm7 9 5-5 5 5', 'M4.5 19.5h15'],
  eye: ['M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12z', 'M12 14.8a2.8 2.8 0 1 0 0-5.6 2.8 2.8 0 0 0 0 5.6z'],
  undo: ['M9 14 4.5 9.5 9 5', 'M4.5 9.5h10a5 5 0 0 1 0 10H11'],
  'rotate-cw': ['M19.5 12a7.5 7.5 0 1 1-7.5-7.5c2.1 0 4.1.8 5.6 2.3l1.9 1.7', 'M19.5 4.5v4h-4'],
  'rotate-ccw': ['M4.5 12a7.5 7.5 0 1 0 7.5-7.5c-2.1 0-4.1.8-5.6 2.3L4.5 8.5', 'M4.5 4.5v4h4'],
  refresh: ['M19.5 5v5h-5', 'M4.5 19v-5h5', 'M18.6 10A7 7 0 0 0 6 7.6L4.5 9.5', 'M5.4 14A7 7 0 0 0 18 16.4l1.5-1.9'],
  play: ['M8 5.5v13l10-6.5z'],
  pause: ['M8.5 5.5v13', 'M15.5 5.5v13'],
  stop: ['M6.5 6.5h11v11h-11z'],
  plus: ['M12 5v14', 'M5 12h14'],
  // Pages stacked into one: combining documents.
  layers: ['M12 4 3.5 8.5 12 13l8.5-4.5z', 'M3.5 12.5 12 17l8.5-4.5', 'M3.5 16.5 12 21l8.5-4.5'],
  // Cutting a document in two.
  scissors: ['M8.5 6a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0z', 'M8.5 18a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0z', 'M7.8 7.8 12 12', 'M20 4 7.8 16.2', 'M14.5 14.5 20 20'],
  trash: ['M4.5 7h15', 'M9.5 7V4.5h5V7', 'M6.5 7l1 12.5h9L17.5 7'],
  server: ['M4 4.5h16v6H4z', 'M4 13.5h16v6H4z', 'M7.5 7.5h.1', 'M7.5 16.5h.1'],
  cloud: ['M7 18.5a4.5 4.5 0 0 1-.6-9A6 6 0 0 1 18 10a4 4 0 0 1-.5 8.5z'],
  printer: ['M7 9V4h10v5', 'M7 17H5a1.5 1.5 0 0 1-1.5-1.5v-5A1.5 1.5 0 0 1 5 9h14a1.5 1.5 0 0 1 1.5 1.5v5A1.5 1.5 0 0 1 19 17h-2', 'M7 14h10v6H7z'],
  user: ['M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8z', 'M4.5 20a7.5 7.5 0 0 1 15 0'],
  logout: ['M14 4.5h4a1.5 1.5 0 0 1 1.5 1.5v12a1.5 1.5 0 0 1-1.5 1.5h-4', 'M10 16.5 5.5 12 10 7.5', 'M5.5 12H15'],
  sparkle: ['M12 3.5l1.8 5.2 5.2 1.8-5.2 1.8L12 17.5l-1.8-5.2-5.2-1.8 5.2-1.8z'],
  calendar: ['M4.5 6.5h15v13h-15z', 'M4.5 10.5h15', 'M8.5 4v4', 'M15.5 4v4'],
  tag: ['M3.5 12.5V4.5h8l9 9-8 8z', 'M8 8.5h.1'],
  key: ['M14.5 9.5a5 5 0 1 1-1.5-3.6', 'M13 10.5l7.5 0V14', 'M17.5 10.5V13'],
  rocket: ['M12 15.5 8.5 12C10 6.5 14 3.5 20.5 3.5 20.5 10 17.5 14 12 15.5z', 'M8.5 12H5l2.5-3.5h4', 'M12 15.5V19l3.5-2.5v-4', 'M6 17.5c-1 1-1.5 3-1.5 3s2-.5 3-1.5'],
}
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
    <template v-if="name === 'spinner'">
      <circle cx="12" cy="12" r="7.5" stroke-width="2.4" opacity="0.25" />
      <path d="M19.5 12A7.5 7.5 0 0 0 12 4.5" stroke-width="2.4" />
    </template>
    <template v-else-if="name === 'dot'">
      <circle cx="12" cy="12" r="4.5" fill="currentColor" stroke="none" />
    </template>
    <template v-else-if="name === 'circle'">
      <circle cx="12" cy="12" r="5" stroke-width="2" />
    </template>
    <template v-else-if="name === 'check-circle'">
      <circle cx="12" cy="12" r="8.5" />
      <path d="m8.3 12.3 2.6 2.6 4.9-5.4" />
    </template>
    <template v-else-if="name === 'info'">
      <circle cx="12" cy="12" r="8.5" />
      <path v-for="d in paths.info" :key="d" :d="d" />
    </template>
    <template v-else-if="name === 'check'">
      <path d="m5 12.5 4.5 4.5L19 7.5" stroke-width="2.4" />
    </template>
    <template v-else>
      <path v-for="d in paths[name] ?? []" :key="d" :d="d" />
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
