# Docifier

Watches a scanner's output folder, reads each new PDF with a local vision
LLM, and suggests where it belongs in your existing document archive — a
destination folder and a filename that follow your existing conventions.
Nothing moves until you approve it in a small local review UI. Everything
runs on your machine; no document content is ever sent anywhere else.

## How it works

1. A background watcher notices a new, fully-written PDF in your upload
   folder.
2. Its pages are rendered to images and read by a local vision model
   (default: **Qwen3-VL 4B** via Ollama) — no separate OCR engine needed,
   it transcribes and understands the document in one pass.
3. The extracted content is embedded (default: **embeddinggemma**) and
   compared against an index of your existing archive, built from file
   paths and filenames, to retrieve the most similar already-filed
   documents.
4. Those neighbors (plus any past corrections you've made) ground a second
   model call that proposes a destination folder and filename matching your
   existing conventions.
5. The suggestion lands in a review queue at `http://localhost:8787`, where
   you can accept, edit, or reject it. Only on accept does the file
   actually move.
6. Every accepted correction is stored and used as a few-shot example for
   future suggestions, so it improves as you use it.

The review UI is a Vue 3 SPA (see `/web`) talking to a small JSON API, built
straight into the `docifier` binary — still a single executable to run or
deploy.

## Configuration

The upload folder, archive folder, Ollama host and both models are all
editable from the **Settings** page in the UI — changes apply immediately
(the watcher restarts on a new upload folder, the archive gets re-indexed on
a new archive folder, no process restart needed). CLI flags only *seed*
these values the first time the app ever runs, against an empty database;
once a settings row exists, the UI is authoritative and flags passed on
later runs are ignored for whichever fields are already set.

If the app starts with neither flags nor previously-saved settings, it
doesn't fail — it comes up with the API/UI running but the watcher and
indexer idle, and the UI shows a **setup wizard** (pick both folders, with a
server-side folder browser so you don't have to know exact paths by heart;
confirm or change the models) before anything else is reachable.

## Prerequisites

- Go 1.21+
- Node 20+ (only to build/change the frontend — see [web/README.md](web/README.md);
  the built UI is committed so a plain `go build` works without Node too)
- A C compiler (cgo is used for PDF rendering and SQLite) — Xcode Command
  Line Tools on macOS, `build-essential` on Linux, a MinGW toolchain on
  Windows.
- [Ollama](https://ollama.com) running locally, with the models pulled:

  ```sh
  ollama pull qwen2.5:1.5b
  ollama pull embeddinggemma
  ```

  OCR is handled separately by a dedicated sidecar (see `/ocrservice`), so
  this model's only job is proposing a filename from a few similar,
  already-filed examples — a small instruct model like `qwen2.5:1.5b` is
  plenty and keeps memory use low; no vision capability is needed. A
  bigger model (e.g. `qwen2.5:7b`) can still be used if you have the
  headroom, but won't meaningfully improve this small a task.

## Run with Docker Compose (recommended)

This starts Ollama, pulls the two models on first run, and starts docifier,
all wired together.

```sh
cp .env.example .env
# edit .env: set UPLOAD_DIR and ARCHIVE_DIR to real host paths

docker compose up -d
```

Then open `http://localhost:8787` and drop a PDF into `UPLOAD_DIR`. Logs:
`docker compose logs -f docifier`.

Notes:
- `UPLOAD_DIR`/`ARCHIVE_DIR` in `.env` still matter in Docker specifically
  because they're *bind mounts*, fixed when the container starts — the
  Settings page's folder picker only sees paths inside the container (i.e.
  whatever's already mounted), it can't reach new host paths. The picker is
  most useful running from source (below); in Docker, `.env` is the real
  way to set folders, while Settings is still fully useful for switching
  models or the Ollama host live.
- The archive catalog persists in a named volume (`docifier_db`) and Ollama's
  models in another (`ollama_data`), so `docker compose down` (without `-v`)
  keeps both across restarts.
- **macOS:** Docker Desktop cannot pass the GPU through to containers, so the
  bundled Ollama container runs on CPU only — noticeably slower for a vision
  model. For real use on a Mac, install Ollama natively
  (https://ollama.com, uses Metal) and point `.env`'s `OLLAMA_HOST` at
  `http://host.docker.internal:11434`, then start only docifier:
  `docker compose up -d docifier`.
- **Linux with an NVIDIA GPU:** install the `nvidia-container-toolkit`, then
  uncomment the `deploy.resources` block under the `ollama` service in
  `docker-compose.yml`.
- Bind-mounted host paths must be ones Docker Desktop is allowed to share
  (Settings → Resources → File sharing on macOS/Windows).

## Run from source (without Docker)

```sh
go build -o docifier ./cmd/docifier

./docifier \
  -upload-dir "/path/to/scanner/upload" \
  -archive-dir "/path/to/existing/archive"
```

Both flags are optional — omit them (or just run `./docifier` with no flags
at all on a fresh database) and the UI opens straight into the setup wizard
instead. Either way, once the archive folder is known, first run crawls it
once to build the retrieval index (one embedding call per existing file —
with a large archive this can take a while in the background, but it's a
one-time cost; subsequent runs/re-scans only index new files). Then open
`http://localhost:8787` and drop a PDF into the upload folder. Processing a
document requires Ollama running locally with the configured models already
pulled (see Prerequisites above) — the watcher and UI work fine without it,
individual documents just land in a "failed to process" state until it's
reachable.

To change the frontend itself, see [web/README.md](web/README.md) — in short,
run `go run ./cmd/docifier ...` in one terminal and `cd web && npm run dev`
in another for hot-reloading UI development against the real API.

### Flags

| Flag | Default | Meaning |
|---|---|---|
| `-upload-dir` | *(none)* | Folder the scanner writes new PDFs to — seeds Settings on first run |
| `-archive-dir` | *(none)* | Root of your existing, already-organized archive — seeds Settings on first run |
| `-db` | `docifier.db` | SQLite catalog/state database path |
| `-ollama-host` | `http://localhost:11434` | Local Ollama server — seeds Settings on first run |
| `-vision-model` | `qwen2.5:1.5b` | Model used for filename suggestions — seeds Settings on first run |
| `-embed-model` | `embeddinggemma` | Model used for retrieval embeddings — seeds Settings on first run |
| `-http-addr` | `:8787` | Review UI address |
| `-max-pages` | `3` | Pages per document rendered for OCR |
| `-render-dpi` | `150` | DPI used when rendering pages to images |
| `-top-k` | `8` | Similar archived documents retrieved as grounding |
| `-top-k-corrections` | `3` | Similar past corrections included as few-shot examples |

The folder/host/model flags only take effect the first time the app runs
against a given database; after that, edit them in the Settings page
instead (see Configuration above). The rest (`-db`, `-http-addr`,
`-max-pages`, `-render-dpi`, `-top-k*`) are CLI-only and apply on every run.

## Current scope

This is the first working build: watcher → extraction → retrieval →
suggestion → review → accept/reject, with corrections feeding back into
future suggestions, plus a settings UI/setup wizard for folders and models.
Not yet built:

- Background enrichment of existing archive entries with *content*
  embeddings (today, existing files are indexed by path/filename only,
  which already carries most of the taxonomy signal; newly accepted
  documents do get content embeddings).
- Packaged installers (today it's `go build` per platform).
- Anything beyond PDFs.
