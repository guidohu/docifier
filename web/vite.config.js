import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vite'

// https://vite.dev/config/
export default defineConfig({
  plugins: [vue()],
  server: {
    // `npm run dev` runs against a separately-running `docifier` binary
    // (go run ./cmd/docifier ...) for live-reloading the UI without
    // rebuilding the Go binary on every change.
    proxy: {
      '/api': 'http://localhost:8787',
      '/thumbnail': 'http://localhost:8787',
    },
  },
  build: {
    // Written straight into the Go module so internal/webui can
    // //go:embed it directly (embed can't reach outside its package dir).
    outDir: '../internal/webui/dist',
    emptyOutDir: true,
  },
})
