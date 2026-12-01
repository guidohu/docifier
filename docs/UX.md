# Docifier — user journeys and UX principles

This is the record of a UX review of Docifier, from installation to daily use.
It says what a smooth experience means for each journey, what got in the way,
and what was changed. Use it to check future changes against.

The panel:

| Persona | Role | Looked at |
|---|---|---|
| **Mara** | UX engineer | flows, state, information architecture, established patterns |
| **Jonas** | Visual / product designer | hierarchy, consistency, trust |
| **Ruth** | End user | files the family's paperwork weekly; not technical |
| **Tom** | End user and administrator | self-hoster who installs and runs it |
| **Felix** | UI software engineer | feasibility, risk, a11y, backend fit |

## Vocabulary (one word per thing)

| Thing | Name in the UI | Was |
|---|---|---|
| The page with new documents | **Inbox** | Review queue |
| Folders new documents arrive in | **Inbox folders** | Uploads / input folders / upload folders |
| Where filed documents live | **Archives** — each a named archive ("Family", "Work") with its own top folder | archive folders of one archive / archive root |
| What Docifier has read from the archive | **Search index** | catalog / index |
| List the archive for changes | **Check for changes** | Scan archive |
| Read what's not indexed | **Index N new documents** | Index missing documents |
| Read everything again | **Rebuild index** | Full re-index |
| Decline a suggestion | **Don't file** (list: *Not filed*) | Reject / Rejected |
| Throw away a bad scan | **Delete** (asks first; deletes the file from the inbox folder) | Remove / Discard |
| Run the pipeline again | **Suggest again** | Reprocess |
| Undo a filing | **Undo** (toast) / **Send back to Inbox** | Undo / Send back to review |
| Product name in prose | **Docifier** | docifier / Docifier |

The binary, the Compose service and commands stay `docifier`.

## Journeys, and what smooth means for each

### J1 — Install (Tom)

**Smooth:** one copy, one command, and an honest expectation of how long the
first start takes. No source-build prerequisites to read through first.

- *Found:* the quick start was at line 360 of the README, after Go/C compiler
  prerequisites. The first start silently downloads ~10 GB, so :8787 stays
  dark for minutes with no explanation. `.env.example` mixed the one required
  line with pages of tuning.
- *Changed:* README opens with a 5-step **Quick start** and the "5–15 minutes
  on first start, watch with `docker compose ps`" expectation. "Using it"
  comes next, and everything else moved under **Reference**. `.env.example` now
  has a *Required* block (one line) and *Optional* blocks grouped by topic.

### J2 — First account (Tom)

**Smooth:** the app tells the administrator exactly what to do, in order, with
copy-ready text. No `$`-escaping puzzles.

- *Found:* the login page said "nobody can log in until the administrator
  adds a user". On a home install the reader *is* the administrator. The
  documented `docker compose run --rm docifier hash-password` starts Ollama,
  pulls the models and waits up to 8 minutes for OCR to be healthy, all just
  to hash a password.
- *Changed:* in setup mode the login page is a 3-step guide (create entry →
  paste into `.env` → `docker compose up -d`). The password page gives the
  **complete `DOCIFIER_USERS=` line** with `$$` already applied, plus the next
  two steps, and keeps other formats under a disclosure. All docs use
  `--no-deps`. The setup-mode log line points at the browser.
- *Challenge:* Tom wanted first-account creation in the browser, as
  Immich/Jellyfin do. Felix: whoever reaches the instance first would own
  it, and it would change the config-file account model.
  **Agreed:** keep accounts in config for now; follow-up F1 below.

### J3 — First login and setup (Ruth)

**Smooth:** a checklist that says what is needed, in which order, what is
done, and what comes next — ending in "You're all set".

- *Found:* a welcome paragraph above five tabs. The first tab was optional
  (ownCloud "Connections"), the order was inbox first, and there was no sense
  of being finished.
- *Changed:* a **setup checklist** appears on the Inbox, the Archive page and
  the top of Settings until setup is complete:
  ① Choose your archive → ② Choose where new documents arrive →
  ③ Let Docifier read your archive (progress shown).
  Saving the archive moves on to the inbox step automatically. Finishing ends
  with a toast offering **Go to Inbox**. Tabs are reordered to *Archive,
  Inbox folders, ownCloud, Statistics, System*. Old tab URLs redirect.
- *Challenge:* Ruth expected "where my scans go" first. Mara: the archive
  has to be indexed before suggestions are any good, and indexing is the
  slow step, so starting it first saves the most time. **Agreed:** archive
  first, and the step text explains why.

### J4 — Index the archive (Ruth, Tom)

**Smooth:** the page opens with the answer ("1,234 of 1,300 indexed"), not
a button to find out. One obvious next action. Plain words.

- *Found:* "Scan archive" (Ruth: "with my scanner?"). On first visit the
  numbers were unknown until the user pressed Scan. Three equal-weight buttons
  plus a footnote explaining them. Progress was only visible on this page, so
  poor suggestions during the first index went unexplained.
- *Changed:* the archive is checked automatically when it hasn't been since
  startup. A headline figure with a coverage bar, one sentence of state, one
  primary action (**Index N new documents** / **Pause** / **Resume** /
  **Start indexing**), **Check for changes** as secondary, and **Rebuild
  index…** as a quiet link behind a confirmation. Indexing progress also
  shows in the header and as a note in the Inbox.
- *Challenge:* Tom: don't re-list a huge ownCloud archive on every visit.
  **Agreed:** auto-check only when it has never been checked since startup.
  Ruth asked for auto-indexing after a check. Felix: that overrides a
  deliberate *Stop* and causes surprise CPU load. **Agreed:** no auto-index;
  the primary button makes it one click.

### J5 — Process the inbox, daily (Ruth)

**Smooth:** a familiar mail-client layout. See the document, see the
suggestion, press one key, move on. Explanations exist but stay out of the
way.

- *Found:* every pending document was a tall card with everything expanded
  (chips, details, folder listing of up to 40 files, three buttons). Accepted
  and rejected lists were appended to the same page. There was no keyboard
  flow and no confirmation of where a file went. The single "Why this
  suggestion?" block sat far from the fields it explained. A "73% confidence"
  badge implied false precision.
- *Changed:*
  - **Three panes** (≥1280 px): list | document | decision. 760–1280 px: list
    | decision with **View document**. Phone: list → detail with back.
  - **List rows**: thumbnail, proposed filename, destination folder, age, and
    a *Check* tag on low confidence. Grouped *Ready / Being read / Couldn't be
    read*. A segmented control switches to *Not filed*.
  - **Decision panel**: Folder → Document date → Filename, each with its own
    **Why?** (similar documents and match %, the dates found with what each is
    and its likelihood, the naming examples followed). Prompts sit under
    *Technical details*. The folder's existing files are one click away, with
    **Name like this**; a name clash is flagged inline and blocks Accept.
    **Will be filed as** shows the exact result.
  - **Accept** (⌘/Ctrl+↵) files it, shows a toast with **Undo**, and selects
    the next document. ↑/↓ (or j/k) move through the list.
  - Confidence is shown as *High / Medium / Low — please check*, with the %
    in a tooltip.
- *Challenges:* Ruth wanted the big PDF; the document pane is the largest.
  Ruth worried that auto-advance could accept the next document by mistake.
  Mara: the shortcut needs ⌘/Ctrl, focus doesn't land in a field, and Undo is
  always offered. **Agreed.** Ruth asked whether "Reject" deletes her paper.
  **Agreed:** rename it **Don't file**, with a tooltip saying it stays in the
  inbox folder.

### J6 — Correct a mistake (Ruth)

**Smooth:** undo where you acted, and find older filings by searching.

- *Changed:* an immediate **Undo** in the toast. **Archive › Recently filed**
  (searchable, also linked from the Inbox footer) has **Send back to Inbox**,
  with an inline confirmation that explains Docifier forgets that filing.

### J7 — Browse the archive (Ruth)

**Smooth:** it behaves like a file manager.

- *Found:* clicking a file did nothing. An orange dot meant "not indexed",
  which reads as an error. Browsing was buried below stats and activity.
- *Changed:* **Browse** and **Recently filed** are tabs directly under the
  index card. Clicking a folder opens it; clicking a PDF previews it;
  download is an icon. A filter appears in large folders. The not-indexed
  mark is a neutral hollow circle.

### J8 — Something is wrong (everyone)

**Smooth:** you're never left guessing whether it's broken or just slow,
what's affected, and whether anything is lost.

- *Found:* the UI could not tell whether Ollama or OCR were up. Documents
  simply failed one by one.
- *Changed:* a new endpoint `GET /api/system` (engine health cached for 15 s,
  plus the user's inbox counts from one cheap `GROUP BY` query) feeds a
  **status pill** in the header: *Ready / Reading N documents / Indexing 40% /
  Needs attention*, with a details popover. When the engines are down, the
  Inbox shows only the root cause ("New documents can't be read right now …
  they wait here until it's back"), not its symptoms. Failed documents say
  in which step they failed and offer **Try again**. The Archive page says
  indexing needs the language-model server instead of offering an action
  that would fail. Settings › System shows each engine's status.

### J9 — Add a scanner share (Tom, Ruth)

Kept as it was. The guided **Add inbox folder** dialog and the "enter this
login in your scanner now" card were already good. Wording was aligned
("inbox folder"), and removing an inbox folder now applies immediately after
a confirmation that explains the consequences. Adding was already immediate,
so the two now behave the same.

### J10 — Several archives (Ruth)

**Smooth:** archives are things you have — "Family", "Work" — not folders of
one archive. Each has a name, a location and its own progress; suggestions
say which archive a document goes into.

- *Changed:* Settings › **Archives** lists one card per archive (name, where
  it is, how much is indexed) with **Rename** and remove, and **Add an
  archive** opens the same guided dialog as inbox folders (where → top folder
  → name). Every change applies at once, with no Save button. A single archive
  keeps its name too. The page is called **Archives**; the browser's top level
  is *All archives* with each archive listed. The Inbox step is called
  *Archive and folder*, and the summary reads
  **Will be filed in “Arbeitgeber” as:** `open_systems/210122_Lohnabrechnung.pdf`.
  Server messages say "archive" and "inbox folder".
- *Challenge:* Felix: renaming must not lose the index, queue or corrections.
  Checked: the existing re-mapping keys archives by identity, not name, and a
  single archive is never prefixed, so a rename is safe. Ruth asked for the
  archive tag on every path even with one archive. Jonas: noise when there
  is only one. **Agreed:** the tag appears only with several; the summary box
  always names the archive.

## Design system

`web/src/style.css` is the single source for tokens and shared blocks:
buttons (`btn`, `-primary`, `-ghost`, `-danger`, `-sm`, `-lg`, `-icon`), form
controls (sans-serif by default, `.mono` only for paths and filenames),
`alert-*`, `pill-*`, `chip`, `tabs`, `seg`, `progress`, `skeleton`,
`empty-state`, `modal*`, `dl`, `kbd`, and visible focus rings. Views no longer
redefine these. `ui.js` + `UiHost.vue` provide `confirmDialog()` (replacing
every `window.confirm`) and `toast()` with an optional action. `Icon.vue`
holds one line-icon set. The browser tab title carries the inbox count:
`(3) Inbox · Docifier`.

## Agreement

All five personas signed off on J1–J9 as implemented, given the follow-ups
below.

## Follow-ups (agreed, not built yet)

- **F1 — Browser-based first account.** Create the first user in the browser,
  guarded by a one-time setup token printed in the log (as Jupyter and
  Portainer do), and persisted alongside the configured users. Removes the
  edit-`.env`-and-restart step.
- **F2 — Storage folder name.** `./_tmp` signals "throwaway" and invites
  deletion. Change the default to `./data` for new installs, with a migration
  note. It was not changed silently because existing installs would appear
  empty.
- **F4 — Show server paths relative to the user's root.** With a long local
  root, rows show long absolute paths.
- **F5 — `-text-model` alias** for the historical `-vision-model` flag name.
- **F6 — Real thumbnails for processing items and a page count** in list
  rows.
