# Docifier

Watches scanner output folders, reads each new PDF, and suggests where it
belongs in a document archive — a destination folder and a filename that
follow the archive's existing conventions, including the date prefix its
files use. Nothing moves until you approve it in a small web UI. Several
people can use one installation: each logs in, and has their own upload
folder and archive, either on the server or in their own ownCloud. Document
content stays on your own machines (a local Ollama and OCR service do the
reading); it is never sent to a third party.

## How it works

1. A background watcher notices a new, fully-written PDF in your upload
   folder.
2. Its text is read: the PDF's own text layer if it has a real one,
   otherwise each page is rendered and read by a dedicated OCR sidecar
   (**Surya**, see `/ocrservice`).
3. The text is embedded (default: **embeddinggemma**, long documents are
   cropped to fit the model's context) and compared against an index of
   your existing archive to retrieve the most similar already-filed
   documents. The same lookup yields up to three candidate folders.
4. All dates are extracted from the text (see *Dates* below); a small local
   model (default: **qwen2.5:1.5b**, no vision needed) rates which of them
   is the document's date and writes a short summary.
5. The model proposes the descriptive part of the filename, given the most
   similar filed documents. The folder's naming style — where its files put
   the date and how it is written — is read from those files and applied in
   code, together with the date you pick (see *Filenames* below).
6. The suggestion lands in a review queue at `http://localhost:8787`. Only on
   accept does the file actually move.
7. Every accepted correction is stored and used as a few-shot example for
   future suggestions, so it improves as you use it.

The review UI is a Vue 3 SPA (see `/web`) talking to a small JSON API, built
straight into the `docifier` binary — still a single executable to run or
deploy.

## Dates

Letters write dates in many ways, so they are found by a parser rather than
left to the model: `25. März 2025`, `March 25, 2025`, `25 mars 2025`,
`25 marzo 2025`, `25/03/2025`, `03/25/2025`, `2025-03-25`, `25.3.25`, … in
German, English, French, Italian, Spanish, Dutch and Portuguese, tolerating
typical OCR damage (`Marz` for `März`). Numeric dates with slashes are read
day first unless that is impossible (`03/13/2025` is read as US).

The model is shown the first five and last three dates found, each with the
text around it and how often it occurs, and rates how likely each is to be
the date to file the document under. It may only pick from that list. Date
ranges (billing periods and the like) are marked as probably not the date,
unless the date also appears elsewhere on its own.

## Filenames

The model writes only the descriptive part of the name ("Kontoauszug_Privatkonto"),
in the style of the similar files in the most probable folder. The date and
the extension are added by the code, because a small model can't be relied
on to follow a date convention:

- The date layout (`20250325_`, `160901_`, `…_2016-09-01`, `2016-09_`, …),
  its position and separator are read from the folder's existing filenames.
  If that folder has no dated file, the other similar files decide.
- The date you pick on the review card (or the most likely one by default)
  is written in that layout. If no date was found in the document, today's
  date is offered, so a file in a dated folder still gets its prefix.
- **No date** is always an option, and the filename can be edited freely.

## Review UI

- **Review queue** — each suggestion shows the page preview and, on wide
  screens, the real PDF next to it (closable). Pick the folder from the
  candidate chips, the date from the date chips, edit the filename, then
  **Accept**, **Reject** or **Reprocess**.
- **Why this suggestion?** — the similar documents and candidate folders it
  was based on, and every prompt sent to the model (click one to read it in
  full).
- **Reprocess / Reprocess all** — run a document, or everything waiting,
  through the pipeline again, e.g. after changing a model. Runs one document
  at a time.
- **Accepted** — documents docifier has moved into the archive, newest first.
  **Undo** moves one back to the upload folder under the name it arrived with,
  forgets the catalog entry and the correction that move created, and puts the
  document back in the review queue with its suggestion. It refuses, changing
  nothing, if the file is no longer where it was put or its old name is taken
  in the upload folder. (Only documents accepted since this was added can be
  undone; folders the move created are left in place.)
- **Rejected** — rejected files stay in the upload folder and are listed
  here; they are not picked up again after a restart, only by a manual
  **Reprocess**.
- **Archive** — how many documents of the archive are indexed and how many
  are not, and a browser for the archive. **Scan archive** lists it again to
  update those numbers (nothing is indexed). **Index missing documents** reads
  the ones not indexed yet; **Full re-index** reads everything again (e.g. after
  changing the embedding model) and drops entries of files that are gone. A
  running index can be **paused**, resumed or stopped; what is already indexed
  stays, and suggestions keep using the index meanwhile.
- **Settings** — your upload and archive folders (on the server or in ownCloud); the shared models are shown read-only.
- **Log out** — top right; the page also shows who is logged in.

## Users and logging in

Everyone logs in with a username and password. Accounts are defined by the
administrator, in a **configuration file** and/or an **environment
variable** — the username in plain text, the password only as an
**argon2id hash**, never as the password itself.

**Getting a hash.** Open `/password` (for example
`http://localhost:8787/password`), enter a password and copy the hash — the
page also shows it ready to paste into each of the places below. It works
before any user exists. Alternatively, on the server: `docifier hash-password`
(reads the password from the terminal without echoing it, or from stdin).

Because the page sends the password to the server to be hashed, use it
over HTTPS or on localhost; it never stores or logs the password and is rate
limited. Turn it off with `-disable-password-helper` (or
`DOCIFIER_DISABLE_PASSWORD_HELPER=true`) once your users are set up.

**Configuration file** (`-config path`, or `DOCIFIER_CONFIG`) — JSON; see
[docifier.example.json](docifier.example.json):

```json
{
  "users": [
    {"username": "alice", "password_hash": "$argon2id$v=19$m=65536,t=3,p=2$…"},
    {"username": "bob",   "password_hash": "$argon2id$v=19$m=65536,t=3,p=2$…"}
  ],
  "local_root": "/data/{user}"
}
```

A plain `"password"` is refused, and so is any unknown key.

**Environment variable** `DOCIFIER_USERS` — entries `username:hash`,
separated by `;` (quote it in a shell; in a Compose file or `.env`, every `$`
must be doubled, which the `/password` page shows under "Docker Compose"):

```sh
DOCIFIER_USERS='alice:$argon2id$v=19$m=65536,t=3,p=2$…;bob:$argon2id$…'
```

Both can be used together; an entry in the environment replaces a file entry
with the same username. Usernames may contain letters, digits and `. _ @ -`.
Removing a user from the configuration ends their session at once (restart
to apply). With no users at all, docifier still starts, in a *setup mode*
where only `/password` is usable, and says so in the log.

Logins are rate limited, sessions live in memory (a restart logs everyone
out) and last 14 days; the session cookie is `HttpOnly` and `SameSite=Lax`,
and `Secure` when the request came over HTTPS (also behind a reverse proxy
that sets `X-Forwarded-Proto`).

## Each user's folders

After logging in for the first time a user lands on a short **setup
wizard** (later: **Settings**), in steps. First they choose **where their
documents are**: **on the server** or **in their ownCloud**. For ownCloud the
**connection** (URL, username, app password, with a *Test connection* button)
comes next; then they pick their **upload folder** (where their scanner puts
new PDFs) and their **archive folder** (their existing, organized archive).
(A setup with folders in both places is shown as "Mixed" and keeps working;
choosing one of the two options moves them all.)

**Several folders.** A user can have **any number of upload folders and of
archive folders** (up to 10 each), e.g. one per scanner, or a family and a work
archive. With several, each folder is shown under a **name** (made up from its
path unless you give one), and the folders are one tree: a suggestion to file
into the *Finance* folder of the archive called *Family* is `Family/Finance`,
and a scan found in the upload folder *Hall* is `Hall/scan.pdf` (so two scans of
the same name in different folders are two documents). The review card's folder
field must then start with one of the archive names. With a single folder
nothing is prefixed.

Adding, removing or renaming folders does not make docifier start over: the
search index, the review queue, the undo history and past corrections are
re-mapped to the new names, so a second archive means indexing only that one.
Items of a folder you remove go with it. Two folders must not be the same, an
archive must not contain another, and an upload folder must not be an archive
or inside one (new scans would look already filed). A folder that is
unavailable at the moment (an unplugged drive) is skipped, with a warning on
the Settings page, while the others keep working.
The settings are per user — one user's folders, queue, archive index and
corrections are invisible to the others — and apply at once: no restart.

- Documents that already have a suggestion are not sent through the models
  again when watching restarts (after a restart or a change of folders); use
  **Reprocess** for that.
- The Ollama server, OCR service and models are the same for everyone and are
  set by the administrator with flags; Settings shows them read-only.

**Folders on the server** are chosen with a folder picker. Left unrestricted,
any user could pick any folder the docifier process can read, so on a shared
installation set a **local root** (`-local-root`, `DOCIFIER_LOCAL_ROOT` or
`"local_root"` in the file). Put `{user}` in it — `/data/{user}` — to give
every user a root of their own, which they cannot leave and which other users
cannot see. Without `{user}` all users share the one root and can see (and
pick) each other's folders there; docifier warns about both cases at startup.

### ownCloud

A folder can be in a user's own ownCloud, reached over **WebDAV**. In
Settings choose "In my ownCloud" and fill in:

- the **WebDAV URL**, normally `https://your-owncloud/remote.php/dav/files/YOUR-USERNAME/`
  — folders are then given relative to it (`Scans`, `Documents/Archive`);
- the **username**, and an **app password** (ownCloud → Settings → Security
  → App passwords), so the real password is never handed over.

The folder picker browses ownCloud with these details. The connection can be
**saved on its own**, before any folder is chosen (it is checked when you save);
Settings then warns that nothing will be processed until there is at least one
upload folder and one archive folder, and the Review queue and Archive pages say
that no folders have been configured, with a link to Settings. Write the top of
your account as `/`; an empty folder row just means "no folder yet". The upload folder is
created if it does not exist; the archive must exist. New files are found by
checking the upload folder every 30 seconds (ownCloud has no change events).
A scan can be moved between kinds: an upload folder on the server with an
archive in ownCloud, or the reverse, works, and moves between two folders of
one ownCloud are done server-side.

The app password is stored **encrypted** (AES-256-GCM) with the key from
`DOCIFIER_SECRET_KEY` or, if that isn't set, a random key file created next
to the database (`<db>.key`, mode 0600 — keep it with the database; without
it users just enter their app passwords again). The password is never sent
back to the browser; leaving the field empty keeps the stored one, but only
as long as the URL and username are unchanged.

Note that users can make the server connect to any WebDAV URL they type, so
on an installation open to people you don't trust, restrict outgoing
connections from the server or container as you would for any such feature.

## Prerequisites

- Go 1.27+ (see `go.mod`)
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

  Reading pages is the OCR sidecar's job, so the text model only rates
  dates, summarizes and proposes a filename from a few similar, already-filed
  examples — a small instruct model like `qwen2.5:1.5b` is plenty and keeps
  memory use low; no vision capability is needed. A bigger model (e.g.
  `qwen2.5:7b`) can be used if you have the headroom.
- The OCR sidecar (`/ocrservice`, Python + Surya), needed for scanned PDFs
  that have no text layer. Easiest via Docker (`docker compose up -d ocr`,
  listens on `:8000`); without Docker:

  ```sh
  cd ocrservice
  pip install torch --index-url https://download.pytorch.org/whl/cpu
  pip install -r requirements.txt
  uvicorn app:app --port 8000
  ```

  The first start downloads Surya's model weights, which takes a while.

## Run with Docker Compose (recommended)

This starts Ollama, pulls the two models on first run, starts the OCR
sidecar, and starts docifier, all wired together.

```sh
cp .env.example .env
# edit .env: set DOCIFIER_USERS (see "Users and logging in") and DATA_DIR

docker compose up -d
```

**Every `$` in the hash must be written `$$` in `.env`** (Compose reads
`$name` as a variable; an undoubled hash shows up as warnings like `The
"argon2id" variable is not set` and docifier then refuses to start with a
"password hash" error). The `/password` page shows the hash in this form
under "Docker Compose".

To get the first hash, leave `DOCIFIER_USERS` empty for a moment, start
docifier and open `http://localhost:8787/password`; or run
`docker compose run --rm docifier hash-password`. Then log in at
`http://localhost:8787`, choose your folders, and drop a PDF into your upload
folder. Logs: `docker compose logs -f docifier`.

Notes:
- `DATA_DIR` (default `./data`) is mounted into the container; each user is
  confined to `DATA_DIR/<username>` (`-local-root=/data/users/{user}`) and picks
  their upload and archive folders inside it, e.g. their archive can be a
  folder you copy or mount there. Users whose files are in ownCloud need none
  of this. Bind-mounted host paths must be ones Docker Desktop is allowed to
  share (Settings → Resources → File sharing on macOS/Windows).
- A configuration file works as well as `DOCIFIER_USERS`: mount it (see the
  comment in `docker-compose.yml`) and pass `-config`.
- The catalog, users' settings and the key for stored ownCloud passwords live
  in a named volume (`docifier_db`) and Ollama's models in another
  (`ollama_data`; the OCR weights in `ocr_models`), so `docker compose down`
  (without `-v`) keeps them across restarts.
- **macOS:** Docker Desktop cannot pass the GPU through to containers, so the
  bundled Ollama container runs on CPU only — noticeably slower. For real use
  on a Mac, install Ollama natively (https://ollama.com, uses Metal) and point
  `.env`'s `OLLAMA_HOST` at `http://host.docker.internal:11434`, then start only
  docifier: `docker compose up -d docifier`.
- **Linux with an NVIDIA GPU:** install the `nvidia-container-toolkit`, then
  uncomment the `deploy.resources` block under the `ollama` service in
  `docker-compose.yml`.
- Put docifier behind an HTTPS reverse proxy (it sets `X-Forwarded-Proto`)
  if it is reachable beyond your own machine: logins and the password page
  send passwords to it.

### Upgrading from the single-user version

Start the new version with at least one user. Everything the old version
stored — its catalog, review queue, rejected files and corrections, and its
upload/archive folders — is handed to the **first user** in the configuration
(the file's order, then the environment's), once. Then:

- the old `-upload-dir` / `-archive-dir` flags and `UPLOAD_DIR` /
  `ARCHIVE_DIR` are gone: folders are chosen per user in the UI. If you set a
  local root, the adopted folders must lie inside it, or Settings reports a
  problem and you pick them again (the archive is then re-indexed);
- the Ollama host, OCR host and models are flags only now (they were editable
  in Settings); a value you had changed in the UI falls back to the flag's
  default until you pass it.

## Published images

The workflow in `.github/workflows/docker.yml` tests the code and builds two
images, publishing them to the GitHub Container Registry on pushes to `main`
and on `v*` tags (pull requests only check that they build):

| Image | Contents |
|---|---|
| `ghcr.io/<owner>/docifier` | The backend with the review UI embedded — one image, so there is no separate frontend |
| `ghcr.io/<owner>/docifier-ocr` | The OCR sidecar (Surya) |

Both are built for `linux/amd64` and `linux/arm64` and tagged with the branch
name, the short commit sha, `latest` (default branch) and, for `v1.2.3` tags,
`1.2.3` and `1.2`. To run published images instead of building locally,
replace the `build:` entries of the `docifier` and `ocr` services in
`docker-compose.yml` with the matching `image:`. A new package is private
until you make it public under the repository's *Packages* settings.

## Run from source (without Docker)

```sh
go build -o docifier ./cmd/docifier

./docifier hash-password            # prints the hash for your password
DOCIFIER_USERS='alice:<that hash>' ./docifier -ocr-host http://localhost:8000
```

Then open `http://localhost:8787`, log in, and the setup wizard asks for your
folders. Once the archive folder is known, docifier crawls it once to build
the retrieval index (one embedding call per existing file — with a large
archive this can take a while in the background, but it's a one-time cost;
subsequent runs/re-scans only index new files). Then drop a PDF into the
upload folder. Processing a
document requires Ollama running locally with the configured models already
pulled, and, for scanned PDFs, the OCR sidecar (see Prerequisites above) —
the watcher and UI work fine without them, individual documents just land in
a "failed to process" state until they're reachable (use **Retry** or
**Reprocess all** then).

To change the frontend itself, see [web/README.md](web/README.md) — in short,
run `go run ./cmd/docifier ...` in one terminal and `cd web && npm run dev`
in another for hot-reloading UI development against the real API.

### Flags

| Flag | Default | Meaning |
|---|---|---|
| `-config` | *(none)* | JSON configuration file with the users (env `DOCIFIER_CONFIG`) |
| `-local-root` | *(none)* | Confine users' server-side folders to this directory; `/data/{user}` gives each user their own (env `DOCIFIER_LOCAL_ROOT`) |
| `-disable-password-helper` | off | Turn off the public `/password` page (env `DOCIFIER_DISABLE_PASSWORD_HELPER`) |
| `-db` | `docifier.db` | SQLite catalog/state database path |
| `-ollama-host` | `http://localhost:11434` | Local Ollama server |
| `-ocr-host` | `http://localhost:8000` | OCR sidecar |
| `-vision-model` | `qwen2.5:1.5b` | Text model used for date rating, summaries and filenames (the name is historical; no vision needed) |
| `-embed-model` | `embeddinggemma` | Model used for retrieval embeddings |
| `-http-addr` | `:8787` | Review UI address |
| `-max-pages` | `3` | Pages per document that are read (rendered and OCR'd) |
| `-render-dpi` | `150` | DPI used when rendering pages to images |
| `-top-k` | `8` | Similar archived documents retrieved as grounding |
| `-top-k-corrections` | `3` | Similar past corrections included as few-shot examples |
| `-max-dir-candidates` | `3` | Candidate destination folders offered for review |

Besides the flags, these environment variables are read: `DOCIFIER_USERS`,
`DOCIFIER_CONFIG`, `DOCIFIER_LOCAL_ROOT`, `DOCIFIER_DISABLE_PASSWORD_HELPER`
and `DOCIFIER_SECRET_KEY` (protects stored ownCloud passwords; see above). A
flag beats the environment, which beats the file.

`docifier hash-password` is a subcommand that prints an argon2id hash.

## Current scope

Watcher → text extraction (text layer or OCR) → retrieval → date rating and
filename suggestion → review → accept/reject/reprocess, with corrections
feeding back into future suggestions, for several users with their own
folders (on the server or in ownCloud). Not yet built:

- Managing users from the UI (accounts live in the configuration; changing
  them needs a restart) and password changes by the users themselves.
- Other storage than a server folder or ownCloud/WebDAV (S3, Nextcloud-specific
  features, …; a plain WebDAV server may work but is untested).
- Packaged installers (today it's `go build` per platform).
- Anything beyond PDFs.
- Dates beyond the first five and last three of a document are not offered.
