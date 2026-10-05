# Docifier web UI

Vue 3 + Vite SPA for the review queue and archive pages. Talks to the Go
backend's JSON API (`/api/...`) and is normally built straight into the
`docifier` binary — see the top-level README for the full picture.

## Development

Run the Go backend separately (`go run ./cmd/docifier -upload-dir ... -archive-dir ...`,
listening on `:8787`), then:

```sh
npm install
npm run dev
```

This serves the UI on Vite's dev server with hot reload, proxying `/api`
and `/thumbnail` requests to `localhost:8787` (see `vite.config.js`).

## Building

```sh
npm run build
```

Writes straight into `../internal/webui/dist`, which the Go build embeds
via `//go:embed`. **Commit that output** whenever you change anything under
`web/` — it's what lets `go build` work for people without Node installed;
Docker builds regenerate it fresh regardless (see the root `Dockerfile`).
