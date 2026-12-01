# Docifier

Docifier files your scanned paperwork for you. Scan a letter, an invoice or
a contract into a folder; Docifier reads it, suggests where it belongs in
your existing archive — the folder, the date and a filename that follow
the conventions your archive already uses — and files it once you click
**Accept**. Nothing moves without your OK, and every filing can be undone.

Everything runs on your own machine: a local language model (Ollama) and a
local text-recognition service read the documents. Nothing is sent to a
third party. Several people can share one installation, each with their
own archive and inbox.

## Quick start (Docker Compose)

You need Docker with Compose, about 10 GB of free disk space for the models,
and a folder with your existing archive.

1. **Get the code and a configuration file**

   ```sh
   git clone <this repository> docifier && cd docifier
   cp .env.example .env
   ```

2. **Start it**

   ```sh
   docker compose up -d
   ```

   The **first start takes 5–15 minutes**: it downloads the language models
   and the OCR engine. `docker compose ps` shows progress (`docifier` turns
   *running* once everything is ready); `docker compose logs -f` shows the
   details. Later starts take seconds.

3. **Create your account** — open <http://localhost:8787>. As no user exists
   yet, the page walks you through it: choose a username and password, copy
   the line it gives you into `.env` (it replaces `DOCIFIER_USERS=`), and run
   `docker compose up -d` again.

4. **Log in and follow the setup checklist** — add your archive (or several),
   then the folder new scans arrive in. Docifier starts reading your archive
   in the background right away.

5. **Scan something.** It appears in your **Inbox** within a minute.

Your archive and inbox folders on this machine go into `./_tmp/data/<username>/`
(see [Where things are stored](#where-things-are-stored)); folders in
ownCloud and scanner shares (SMB) are set up in the app instead.

> **Reaching it from other devices:** put Docifier behind an HTTPS reverse
> proxy before opening it beyond your own machine — logins send passwords.

## Using it

- **Inbox** — new documents, like a mail inbox. Select one to see it next to
  the suggestion: the **folder**, the **document date** and the **filename**,
  each pre-filled. Click **Why?** next to any of them to see how it was
  worked out (similar documents already filed, the dates found and how
  likely each is, the naming pattern followed). **Will be filed as** shows
  the exact result. **Accept** (<kbd>⌘/Ctrl</kbd>+<kbd>Enter</kbd>) files it
  and moves on to the next; a message offers **Undo**. **Don't file** leaves
  it in your inbox folder, listed under *Not filed*. **Delete** removes a
  scan that went wrong (wrong settings, unreadable) from your inbox folder
  for good, after asking; the trash button on the *Not filed* list deletes
  all of them in one go. <kbd>↑</kbd>/<kbd>↓</kbd> move through the list.
- **Archive** — how much of your archive Docifier has read (the *search
  index*), with **Check for changes** after you've added or moved files
  outside Docifier, and a browser for your archive. **Recently filed** lists
  everything Docifier filed; **Send back to Inbox** undoes a filing: the file
  returns to the inbox folder under the name it arrived with, and Docifier
  forgets that filing so it doesn't learn from it. It refuses, changing
  nothing, if the file was moved or renamed meanwhile or its old name is
  taken.
- **Status** — the pill in the top bar says whether Docifier is *Ready*,
  busy (*Reading 2 documents*, *Indexing 40%*) or *Needs attention* (for
  example, the language model isn't reachable). Click it for details.
- **Settings** — your **Archive**, your **Inbox folders** (on the server, in
  ownCloud, or a network share for a scanner), the **ownCloud** connection,
  processing **Statistics**, and **System** (the shared engines and their
  status).

# Reference

## How it works

1. A background watcher notices a new, fully-written PDF in your upload
   folder.
2. Its text is read: the PDF's own text layer if it has a real one,
   otherwise each page is rendered and read by a dedicated OCR sidecar
   (**Surya**, see `/ocrservice`). Users who turn on *Searchable PDFs* also
   get that text written back into the scan (see below).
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
6. The suggestion lands in your Inbox at `http://localhost:8787`. Only on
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
- The date you pick in the Inbox (or the most likely one by default)
  is written in that layout. If no date was found in the document, today's
  date is offered, so a file in a dated folder still gets its prefix.
- **No date** is always an option, and the filename can be edited freely.
- Under **Settings › Filenames** each user chooses whether filenames start
  with the date: **Auto** (the default — only when the folder's files do, as
  above), **Always** (also in undated folders) or **Never**, and in which
  format (`YYYY-MM-DD`, `YYYYMMDD`, `YYMMDD`, … or *as in the folder*, which
  falls back to `YYYY-MM-DD` for Always in an undated folder). A chosen format
  always puts the date first. The setting applies to documents processed
  after saving; **Suggest again** applies it to one already in the Inbox.

## Searchable PDFs

Scans usually contain only a picture of each page. Docifier reads the text
anyway, so it can write it back into the file as an invisible text layer:
the PDF then looks exactly the same, but can be searched, and its text
selected and copied, in any PDF viewer. Each user turns this on for
themselves under **Settings › Inbox folders › Searchable PDFs** (off by
default).

- Only documents that arrive in the inbox after it is turned on. Files
  already in the archive, or already waiting in the inbox, are not changed.
- Only pages without text of their own get a layer, so PDFs that already
  have text are left as they are. Encrypted and digitally signed PDFs are
  never changed (that would break the signature).
- Every page is read, not just the first `-max-pages` used for the
  suggestion, so long scans take longer to show up in the Inbox.
- The file in the inbox is replaced in one step, before the document shows
  up for review: the new version is written next to it under a hidden name
  and then moved over it, so nothing ever sees a half-written file. In
  ownCloud the original stays available as an earlier version of the file.
  If the file changed while it was being read, it is left alone.
- If writing the layer fails, the document is still suggested as usual and
  the file is left as it was (`docker compose logs docifier` says why).

The layer is written by the OCR sidecar (`/pdf/text-layer`, see
`ocrservice/textlayer.py`), the same way Tesseract and OCRmyPDF do it; the
scanned images are not re-encoded.

## Users and logging in

Everyone logs in with a username and password. Accounts are defined by the
administrator, in a **configuration file** and/or an **environment
variable** — the username in plain text, the password only as an
**argon2id hash**, never as the password itself.

**Getting a hash.** Open `/password` (for example
`http://localhost:8787/password`), enter the username and password and copy
the complete entry (`alice:$$argon2id$$…` for `.env`) — the page also shows it
ready to paste into each of the other places below. It works
before any user exists. Alternatively, on the server: `docifier hash-password`
(with Compose: `docker compose run --rm --no-deps docifier hash-password`)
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
must be doubled, which the `/password` page shows under "Docker Compose / .env"):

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
that sets `X-Forwarded-Proto`). Requests that change anything are refused
when a browser says they come from another site (cross-site request
forgery), and the UI is sent with a Content Security Policy and may not be
framed by other sites.

## Each user's folders

After logging in for the first time a user sees a short **setup
checklist**: first the archive, then the inbox folder (both later under
**Settings**):

1. **Inbox folders** (called *input folders* in older versions) — the folders docifier **watches for new files**; each
   new PDF shows up in the Inbox with a suggestion where to file it.
   *Add an inbox folder* opens a dialog that guides through the three kinds:
   - **Folder on this server** — pick a folder on the machine docifier runs
     on (inside the user's own folder when a local root is set, see below),
     or create one with *New folder*.
   - **Folder in ownCloud** — pick or create a folder in their ownCloud
     (WebDAV). If no ownCloud connection is set up yet, the dialog asks for
     it first (URL, username, app password) and checks it.
   - **New network share (SMB)** — when the administrator has turned it on:
     a share with a login of its own that a scanner, or anyone the user gives
     the login to, can send documents to (see *SMB shares* below).

   A folder added in the dialog is saved straight away.
2. **Archives** — each one a folder with already filed, organized documents,
   for example a *Family* and a *Work* archive. Docifier **indexes** the PDFs
   in them (other files, such as photos, videos or spreadsheets, are left
   out) and **files** accepted documents into them. *Add an archive* opens a dialog: on
   the server or in ownCloud, the archive's top folder, and its **name**. An
   archive is added, renamed (*Rename*) or removed straight away; removing one
   never touches its files.

When a folder is in ownCloud, the **connection** (URL, username, app
password, with a *Test connection* button) appears as a third part.

**Several archives and inbox folders.** A user can have **up to 10 archives
and up to 10 inbox folders**, e.g. a family and a work archive, or one inbox
folder per scanner. Every archive has a **name** (made up from its path unless
you give one). Suggestions then name the archive too — the Inbox reads
*Will be filed in “Family” as: Finance/20250325_Invoice.pdf* — and internally
the archives are one tree: the *Finance* folder of the archive *Family* is
`Family/Finance`,
and a scan found in the input folder *Hall* is `Hall/scan.pdf` (so two scans of
the same name in different folders are two documents). The Inbox's folder
field must then start with one of the archive names. With a single archive
nothing is prefixed.

Adding, removing or renaming folders does not make docifier start over: the
search index, the Inbox, the undo history and past corrections are
re-mapped to the new names, so a second archive means indexing only that one.
Items of a folder you remove go with it. Two folders must not be the same, an
archive must not contain another, and an input folder must not be an archive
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
Settings choose *Folder in ownCloud* (or "In ownCloud" for an archive) and fill in:

- the **WebDAV URL**, typically `https://<domain>/remote.php/webdav` (the newer
  `https://<domain>/remote.php/dav/files/<username>/` works too) — folders are
  then given relative to it (`Scans`, `Documents/Archive`);
- the **username**, and an **app password** (ownCloud → Settings → Security
  → App passwords), so the real password is never handed over.

The folder picker browses ownCloud with these details. The connection can be
**saved on its own**, before any folder is chosen (it is checked when you save);
Settings then warns that nothing will be processed until there is at least one
input folder and one archive folder, and the Review queue and Archive pages say
that no folders have been configured, with a link to Settings. Write the top of
your account as `/`; an empty folder row just means "no folder yet". An input folder is
created if it does not exist; the archive must exist. New files are found by
checking the input folder every 30 seconds (ownCloud has no change events).
A scan can be moved between kinds: an input folder on the server with an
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
docifier itself refuses link-local addresses (such as a cloud's metadata
service at `169.254.169.254`) and multicast/unspecified addresses; servers on
the local network stay reachable.

### SMB shares

Many scanners can only "scan to a network folder" (SMB). For them — or for
anyone who should be able to send documents in — a user adds an input folder
of the kind **New network share (SMB)** and gives it a name, e.g. *Hall*.
docifier creates a **share with a login of its own** for that folder
— share and username are the same, made from the user's name and the folder's
(`alice-hall`) — and shows the login **once**: server, share, the full path
(`\\192.168.1.10\alice-hall`), username and a generated password. Enter them in
the scanner (as a scan-to-SMB / network folder destination, file type PDF).
A scanner that can save to several destinations simply gets one per folder or
per user.

- **The share is only a drop-off point.** A few seconds after the scanner has
  finished a file — it has been closed and then not changed for the quiet
  period (`-smb-quiet`, default 10 s), so a scanner that pauses for the next
  page isn't cut off — docifier moves it into a **private inbox** that is not
  shared, under a name of its own (the arrival time in front of the scanner's
  file name, as many scanners use the same name every time). From then on
  the scan can't be reached over SMB, not even with that folder's login.
  **Until then it can:** while a file is being written and during the quiet
  period, everyone using the same login sees it on the share and can open,
  overwrite or delete it (Samba maps them all to the same user). Give each
  sender a share of its own if they shouldn't see each other's documents.
  The inbox is what docifier watches as the input folder, so the scan
  then shows up in the Inbox like any other. Rejected scans stay in the
  inbox, never on the share. Anything that isn't a PDF is deleted from the
  share and reported next to the folder in Settings.
- **Every login is isolated.** One login opens exactly one share; users never
  see each other's shares, inboxes or documents, and a login can't be moved
  to another user. Passwords are generated (16 letters and digits, which
  scanner panels can type), only their NT hash is kept (encrypted, like the
  ownCloud passwords), and **New password** next to the folder replaces one
  that was lost.
- **Removing** an SMB share (× next to it, then *Save*) deletes its login, share and inbox. It is
  refused while scans from it are still waiting for review (accept or reject
  them first); rejected ones are deleted with it.
- Folders on the server can never be the SMB folder (`-smb-root`), inside
  it or contain it, whatever the local root. The same goes for the folder
  holding docifier's database and key (the folder of `-db`).

**Setting it up (administrator).** Samba runs as a sidecar container
(`/smbservice`), started with the Compose profile `smb`. In `.env`:

```sh
COMPOSE_PROFILES=smb
DOCIFIER_SMB_ROOT=/data/smb
SMB_ADDRESS=192.168.1.10     # how scanners reach this machine (shown in Settings)
SMB_BIND=192.168.1.10        # listen only on the LAN interface
```

The folders live in `STORAGE_DIR/smb` (`./_tmp/smb`), which `storage-init`
creates for docifier's user. docifier and Samba share only that folder:
docifier writes the logins to `smb/etc/accounts` (read-only for Samba), and the
sidecar turns each into a Samba user with one share whenever the file changes;
Samba sees only the shares (`smb/drop`), not the inboxes (`smb/inbox`). Notes:

- **Port 445.** Most scanners can't use another port. It must be free on the
  host: on macOS it is taken while File Sharing is on, on Linux by a Samba
  installed on the host. Never expose it to the internet.
- **Old scanners.** Samba accepts SMB 2.1 and newer with NTLMv2 logins. A
  scanner that only speaks SMB1 or NTLMv1 needs `SMB_MIN_PROTOCOL=NT1` and/or
  `SMB_NTLM_AUTH=yes` — both are insecure and apply to every share; check for a
  firmware update first.
- Scans are taken off the share by a check every second; on Linux docifier
  also follows which files Samba has open (inotify), so a file is never moved
  while the scanner still has it open.

## Docker Compose details

`docker compose up -d` starts Ollama, pulls the two models on first run,
starts the OCR sidecar, and starts docifier, all wired together (see
[Quick start](#quick-start-docker-compose)).

**Every `$` in the hash must be written `$$` in `.env`** (Compose reads
`$name` as a variable; an undoubled hash shows up as warnings like `The
"argon2id" variable is not set` and docifier then refuses to start with a
"password hash" error). The `/password` page shows the complete
`username:hash` entry in this form under "Docker Compose / .env".

To get the first hash, leave `DOCIFIER_USERS` empty for a moment, start
docifier and open `http://localhost:8787/password`; or run
`docker compose run --rm --no-deps docifier hash-password`. Then log in at
`http://localhost:8787`, choose your folders, and drop a PDF into your upload
folder. Logs: `docker compose logs -f docifier`.

### Where things are stored

- Everything is stored in one host folder, `STORAGE_DIR` (default `./_tmp`
  in the project folder); delete it to start from scratch:

  | Folder | Contents |
  |---|---|
  | `db/` | the catalog, Inbox, users' settings and the key for stored ownCloud passwords |
  | `data/` | users' folders on the server |
  | `smb/` | SMB scanner shares, inboxes and logins |
  | `ollama/`, `ocr-models/` | the models (downloaded on first start) |

  The one-shot `storage-init` service creates these folders on every
  `docker compose up` and hands `db/`, `data/` and `smb/` to docifier's user
  (UID 10001). Bind-mounted host paths must be ones Docker Desktop is allowed
  to share (Settings → Resources → File sharing on macOS/Windows).
- Each user is confined to `data/<username>` (`-local-root=/data/users/{user}`)
  and picks their upload and archive folders inside it, e.g. their archive can
  be a folder you copy or mount there. Users whose files are in ownCloud need
  none of this.
- A configuration file works as well as `DOCIFIER_USERS`: mount it (see the
  comment in `docker-compose.yml`) and pass `-config`.
- **macOS:** Docker Desktop cannot pass the GPU through to containers, so the
  bundled Ollama container runs on CPU only — noticeably slower. For real use
  on a Mac, install Ollama natively (https://ollama.com, uses Metal) and point
  `.env`'s `OLLAMA_HOST` at `http://host.docker.internal:11434`, then start only
  docifier: `docker compose up -d docifier`.
- **Linux with an NVIDIA GPU:** install the `nvidia-container-toolkit`, then
  uncomment the `deploy.resources` block under the `ollama` service in
  `docker-compose.yml`.
- **Linux with an Intel GPU** (Arc, or the integrated graphics of Core Ultra
  CPUs): add `docker-compose.intel.yml`, which runs OCR (PyTorch XPU) and
  Ollama (Vulkan) on the GPU:
  `docker compose -f docker-compose.yml -f docker-compose.intel.yml up -d --build`
  (or set `COMPOSE_FILE=docker-compose.yml:docker-compose.intel.yml` in
  `.env`). The host only needs the kernel's GPU driver (`ls /dev/dri`). If
  the GPU doesn't work, OCR falls back to the CPU and says so in
  `docker compose logs ocr`. On the GPU the OCR service restarts itself
  every 500 pages (`OCR_RECYCLE_PAGES`, 0 for never), because its memory use
  grows until the GPU runtime fails, and whenever the GPU stops working;
  docifier waits for it meanwhile.
- **OCR CPU settings:** the OCR service runs on the performance cores only
  when the CPU mixes performance and efficiency cores (recent Intel CPUs),
  which is faster than using all of them. Override with `OCR_CPUS` (`all` or
  a list such as `0-5`) and `OCR_THREADS`; see `ocrservice/app.py`.
- Put docifier behind an HTTPS reverse proxy (it sets `X-Forwarded-Proto`)
  if it is reachable beyond your own machine: logins and the password page
  send passwords to it.

### Upgrading from the single-user version

Start the new version with at least one user. Everything the old version
stored — its catalog, Inbox, rejected files and corrections, and its
upload/archive folders — is handed to the **first user** in the configuration
(the file's order, then the environment's), once. Then:

- the old `-upload-dir` / `-archive-dir` flags and `UPLOAD_DIR` /
  `ARCHIVE_DIR` are gone: folders are chosen per user in the UI. If you set a
  local root, the adopted folders must lie inside it, or Settings reports a
  problem and you pick them again (the archive is then re-indexed);
- the Ollama host, OCR host and models are flags only now (they were editable
  in Settings); a value you had changed in the UI falls back to the flag's
  default until you pass it;
- data is no longer kept in named volumes but in `STORAGE_DIR` (`./_tmp`).
  The old volumes (`docifier_db`, `ollama_data`, `ocr_models`) are not used
  any more. To keep the old database, copy it over before the first start:

  ```sh
  mkdir -p _tmp/db
  docker run --rm -v docifier_docifier_db:/from -v "$PWD/_tmp/db:/to" \
    debian:bookworm-slim cp -a /from/. /to/
  ```

  then remove them: `docker volume rm docifier_docifier_db docifier_ollama_data docifier_ocr_models`.

## Published images

The workflow in `.github/workflows/docker.yml` tests the code and builds the
images below, publishing them to the GitHub Container Registry on pushes to
`main` and on `v*` tags (pull requests only check that they build):

| Image | Tags | Contents |
|---|---|---|
| `ghcr.io/<owner>/docifier` | `latest`, … | The backend with the review UI embedded — one image, so there is no separate frontend |
| `ghcr.io/<owner>/docifier-ocr` | `latest`, … | The OCR sidecar (Surya), on the CPU |
| `ghcr.io/<owner>/docifier-ocr` | `latest-xpu`, … | The OCR sidecar on Intel GPUs (PyTorch XPU, see `docker-compose.intel.yml`); amd64 only |
| `ghcr.io/<owner>/docifier-ollama` | `latest-intel`, … | Ollama with Intel's Vulkan driver, for Intel GPUs; amd64 only. On the CPU, use the official `ollama/ollama` |
| `ghcr.io/<owner>/docifier-smb` | `latest`, … | The Samba sidecar for SMB scanner folders |

Images are built for `linux/amd64` and `linux/arm64` unless noted, and tagged
with the branch name, the short commit sha, `latest` (default branch) and,
for `v1.2.3` tags, `1.2.3` and `1.2` — the Intel GPU variants with `-xpu` or
`-intel` appended (`main-xpu`, `sha-1a2b3c4-xpu`, `1.2.3-xpu`, …). To run
published images instead of building locally, replace the `build:` entries
of the services in `docker-compose.yml` (and `docker-compose.intel.yml`)
with the matching `image:`. A new package is private until you make it
public under the repository's *Packages* settings.

## Run from source (without Docker)

### Prerequisites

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

### Build and run

```sh
go build -o docifier ./cmd/docifier

./docifier hash-password            # prints the hash for your password
DOCIFIER_USERS='alice:<that hash>' ./docifier -ocr-host http://localhost:8000
```

Then open `http://localhost:8787`, log in, and the setup wizard asks for your
folders. Once the archive folder is known, docifier crawls it once to build
the retrieval index (one embedding call per existing PDF — with a large
archive this can take a while in the background, but it's a one-time cost;
subsequent runs/re-scans only index new files). Indexing goes breadth
first: the newest document of every folder is read before any folder's
second one, so every folder can be suggested early on, while the index is
still filling in. Then drop a PDF into an
input folder. Processing a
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
| `-smb-root` | *(none)* | Turn on SMB shares as input folders: the folder shared with the Samba sidecar (env `DOCIFIER_SMB_ROOT`, or `"smb_root"` in the file) |
| `-smb-address` | *(browser's host)* | Server name or IP scanners reach Samba at, shown in Settings (env `DOCIFIER_SMB_ADDRESS`, or `"smb_address"`) |
| `-smb-quiet` | `10s` | How long a closed scan must stay unchanged before it is taken off its share |
| `-disable-password-helper` | off | Turn off the public `/password` page (env `DOCIFIER_DISABLE_PASSWORD_HELPER`) |
| `-db` | `docifier.db` | SQLite catalog/state database path |
| `-ollama-host` | `http://localhost:11434` | Local Ollama server |
| `-ocr-host` | `http://localhost:8000` | OCR sidecar |
| `-vision-model` | `qwen2.5:1.5b` | Text model used for date rating, summaries and filenames (the name is historical; no vision needed) |
| `-embed-model` | `embeddinggemma` | Model used for retrieval embeddings |
| `-http-addr` | `:8787` | Web UI address |
| `-max-pages` | `3` | Pages per document that are read (rendered and OCR'd) for the suggestion; with *Searchable PDFs* on, the rest are OCR'd too, for the text layer only |
| `-render-dpi` | `150` | DPI used when rendering pages to images |
| `-top-k` | `8` | Similar archived documents retrieved as grounding |
| `-top-k-corrections` | `3` | Similar past corrections included as few-shot examples |
| `-max-dir-candidates` | `3` | Candidate destination folders offered for review |

Besides the flags, these environment variables are read: `DOCIFIER_USERS`,
`DOCIFIER_CONFIG`, `DOCIFIER_LOCAL_ROOT`, `DOCIFIER_SMB_ROOT`,
`DOCIFIER_SMB_ADDRESS`, `DOCIFIER_DISABLE_PASSWORD_HELPER`
and `DOCIFIER_SECRET_KEY` (protects stored ownCloud passwords; see above). A
flag beats the environment, which beats the file.

`docifier hash-password` is a subcommand that prints an argon2id hash.

## Current scope

Watcher → text extraction (text layer or OCR) → retrieval → date rating and
filename suggestion → review in the Inbox → accept/don't file/suggest again, with corrections
feeding back into future suggestions, for several users with their own
folders (on the server, in ownCloud, or SMB shares for scanners). Not yet built:

- Managing users from the UI (accounts live in the configuration; changing
  them needs a restart) and password changes by the users themselves.
- Other storage than a server folder, ownCloud/WebDAV or SMB scanner shares (S3, Nextcloud-specific
  features, …; a plain WebDAV server may work but is untested).
- Packaged installers (today it's `go build` per platform).
- Anything beyond PDFs.
- Dates beyond the first five and last three of a document are not offered.
