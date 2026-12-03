// Package store wraps the local SQLite database: per user, the archive
// catalog used for retrieval, the pending-review queue, accepted
// corrections used as feedback examples for future suggestions, and the
// user's storage settings. Every query is scoped to one user, so one
// account can never read or change another's documents.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	stdpath "path"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const schema = `
CREATE TABLE IF NOT EXISTS catalog (
	id                INTEGER PRIMARY KEY AUTOINCREMENT,
	username          TEXT NOT NULL DEFAULT '',
	path              TEXT NOT NULL,
	dir               TEXT NOT NULL,
	filename          TEXT NOT NULL,
	doc_type          TEXT,
	content_text      TEXT,
	embedding         BLOB,
	embedding_source  TEXT NOT NULL DEFAULT 'path',
	indexed_at        DATETIME NOT NULL,
	UNIQUE (username, path)
);

CREATE TABLE IF NOT EXISTS pending (
	id                  INTEGER PRIMARY KEY AUTOINCREMENT,
	username            TEXT NOT NULL DEFAULT '',
	source_path         TEXT NOT NULL,
	extracted_text      TEXT,
	doc_type            TEXT,
	doc_date            TEXT,
	summary             TEXT,
	suggested_dir       TEXT,
	suggested_filename  TEXT,
	candidates_json     TEXT,
	neighbors_json      TEXT,
	date_options_json   TEXT,
	prompts_json        TEXT,
	rationale           TEXT,
	confidence          REAL,
	thumbnail_png       BLOB,
	status              TEXT NOT NULL DEFAULT 'pending',
	error               TEXT,
	error_stage         TEXT,
	stage               TEXT,
	stage_detail        TEXT,
	stage_progress      REAL,
	stage_output        TEXT,
	created_at          DATETIME NOT NULL,
	resolved_at         DATETIME,
	accepted_path       TEXT,
	correction_id       INTEGER,
	UNIQUE (username, source_path)
);

CREATE TABLE IF NOT EXISTS corrections (
	id                  INTEGER PRIMARY KEY AUTOINCREMENT,
	username            TEXT NOT NULL DEFAULT '',
	extracted_text      TEXT,
	doc_type            TEXT,
	suggested_dir       TEXT,
	suggested_filename  TEXT,
	final_dir           TEXT NOT NULL,
	final_filename      TEXT NOT NULL,
	embedding           BLOB,
	created_at          DATETIME NOT NULL
);

-- One row per user: where their scans arrive and where their archive is,
-- each either a folder on the server or a folder in their ownCloud.
CREATE TABLE IF NOT EXISTS user_settings (
	username                TEXT PRIMARY KEY,
	upload_kind             TEXT NOT NULL DEFAULT '',
	upload_path             TEXT NOT NULL DEFAULT '',
	archive_kind            TEXT NOT NULL DEFAULT '',
	archive_path            TEXT NOT NULL DEFAULT '',
	owncloud_url            TEXT NOT NULL DEFAULT '',
	owncloud_user           TEXT NOT NULL DEFAULT '',
	owncloud_password_enc   TEXT NOT NULL DEFAULT '',
	-- 1: give scans in the inbox an invisible OCR text layer (see TextLayer).
	text_layer              INTEGER NOT NULL DEFAULT 0,
	updated_at              DATETIME
);

-- A user's upload and archive folders, in order: any number of each, each
-- either on the server or in their ownCloud. (The upload_*/archive_* columns
-- of user_settings are from when there was one of each; they are read once,
-- for users who haven't saved folders since, and cleared on the next save.)
CREATE TABLE IF NOT EXISTS user_folders (
	username  TEXT NOT NULL,
	role      TEXT NOT NULL,
	position  INTEGER NOT NULL,
	kind      TEXT NOT NULL,
	path      TEXT NOT NULL DEFAULT '',
	name      TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (username, role, position)
);

-- Indexing a user stopped, so it is not started again on its own (when the
-- app restarts or the archive changes) until they start it themselves. A
-- row exists only while indexing is stopped; mode is "missing" or "full".
CREATE TABLE IF NOT EXISTS index_state (
	username    TEXT PRIMARY KEY,
	mode        TEXT NOT NULL DEFAULT 'missing',
	stopped_at  DATETIME NOT NULL, -- when it was stopped (or paused)
	state       TEXT NOT NULL DEFAULT 'stopped' -- 'stopped' or 'paused'
);

-- SMB logins for scanners: one per SMB upload folder, owned by one user.
-- The account name is also the share name; nt_hash_enc is the NT hash of its
-- password (what Samba needs), encrypted with the secret box. The password
-- itself is never stored.
CREATE TABLE IF NOT EXISTS smb_accounts (
	account      TEXT PRIMARY KEY,
	username     TEXT NOT NULL,
	nt_hash_enc  TEXT NOT NULL,
	created_at   DATETIME DEFAULT CURRENT_TIMESTAMP
);

-- The single-user settings table of earlier versions; only read once, to
-- hand its folders to the first user (see AdoptLegacyData).
CREATE TABLE IF NOT EXISTS processing_stats (
	username     TEXT NOT NULL,
	kind         TEXT NOT NULL,
	path         TEXT NOT NULL,
	dir          TEXT NOT NULL,
	started_at   TEXT NOT NULL,
	total_ms     INTEGER NOT NULL,
	pages        INTEGER NOT NULL DEFAULT 0,
	ocr_pages    INTEGER NOT NULL DEFAULT 0,
	steps_json   TEXT NOT NULL,
	PRIMARY KEY (username, kind, path)
);

CREATE TABLE IF NOT EXISTS settings (
	id            INTEGER PRIMARY KEY CHECK (id = 1),
	upload_dir    TEXT NOT NULL DEFAULT '',
	archive_dir   TEXT NOT NULL DEFAULT '',
	ollama_host   TEXT NOT NULL DEFAULT '',
	ocr_host      TEXT NOT NULL DEFAULT '',
	vision_model  TEXT NOT NULL DEFAULT '',
	embed_model   TEXT NOT NULL DEFAULT '',
	updated_at    DATETIME
);
`

type DB struct {
	*sql.DB
}

// pendingColumns is every column of pending after username, in the order
// used when rebuilding the table during the multi-user migration.
const pendingColumns = `source_path, extracted_text, doc_type, doc_date, summary, suggested_dir, suggested_filename,
	candidates_json, neighbors_json, date_options_json, prompts_json, rationale, confidence, thumbnail_png, status,
	error, error_stage, stage, stage_detail, stage_progress, stage_output, created_at, resolved_at`

const catalogColumns = `path, dir, filename, doc_type, content_text, embedding, embedding_source, indexed_at`

func Open(path string) (*DB, error) {
	if err := checkWritable(path); err != nil {
		return nil, err
	}
	// A new database is readable by docifier's user only: it holds the text
	// of every user's documents. (SQLite gives its -wal and -shm files the
	// same mode as the database.) An existing file keeps the mode it has.
	if f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600); err == nil {
		f.Close()
	}

	// A single connection avoids SQLITE_BUSY from concurrent writers; the
	// app's throughput is low, so serializing is fine.
	db, err := sql.Open("sqlite3", path+"?_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	db.SetMaxOpenConns(1)

	fail := func(format string, args ...any) (*DB, error) {
		db.Close()
		return nil, fmt.Errorf(format, args...)
	}

	// Databases from before the multi-user version have the old shape of
	// catalog and pending (no username, UNIQUE on the path alone). Rebuild
	// them before the schema below would (not) touch them.
	if err := rebuildLegacyTables(db); err != nil {
		return fail("migrate to multi-user: %w", err)
	}

	if _, err := db.Exec(schema + namingSchema); err != nil {
		return fail("migrate schema: %w", err)
	}

	// Lightweight migrations for databases that predate individual
	// columns: CREATE TABLE IF NOT EXISTS is a no-op on an existing table,
	// so add them explicitly and ignore "already there".
	for _, stmt := range []string{
		`ALTER TABLE pending ADD COLUMN error_stage TEXT`,
		`ALTER TABLE pending ADD COLUMN stage TEXT`,
		`ALTER TABLE pending ADD COLUMN stage_detail TEXT`,
		`ALTER TABLE pending ADD COLUMN stage_progress REAL`,
		`ALTER TABLE pending ADD COLUMN stage_output TEXT`,
		`ALTER TABLE settings ADD COLUMN ocr_host TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE pending ADD COLUMN candidates_json TEXT`,
		`ALTER TABLE pending ADD COLUMN neighbors_json TEXT`,
		`ALTER TABLE pending ADD COLUMN date_options_json TEXT`,
		`ALTER TABLE pending ADD COLUMN prompts_json TEXT`,
		`ALTER TABLE catalog ADD COLUMN doc_type TEXT`,
		`ALTER TABLE corrections ADD COLUMN username TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE pending ADD COLUMN accepted_path TEXT`,
		`ALTER TABLE pending ADD COLUMN correction_id INTEGER`,
		`ALTER TABLE index_state ADD COLUMN state TEXT NOT NULL DEFAULT 'stopped'`,
		`ALTER TABLE user_settings ADD COLUMN text_layer INTEGER NOT NULL DEFAULT 0`,
	} {
		if _, err := db.Exec(stmt); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return fail("migrate (%s): %w", stmt, err)
		}
	}

	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_pending_user_status ON pending (username, status)`,
		`CREATE INDEX IF NOT EXISTS idx_catalog_user ON catalog (username)`,
		`CREATE INDEX IF NOT EXISTS idx_corrections_user ON corrections (username)`,
		`CREATE INDEX IF NOT EXISTS idx_processing_stats_dir ON processing_stats (username, kind, dir)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			return fail("create index: %w", err)
		}
	}

	// Only PDFs are indexed; earlier versions also catalogued every other
	// file in the archive (videos, spreadsheets, ...), by name only. Forget
	// those, so they no longer show up as filing examples. (LIKE is
	// case-insensitive for ASCII, so ".PDF" stays too.)
	if _, err := db.Exec(`DELETE FROM catalog WHERE path NOT LIKE '%.pdf'`); err != nil {
		return fail("forget files that aren't PDFs: %w", err)
	}

	return &DB{db}, nil
}

func hasColumn(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// rebuildLegacyTables recreates catalog and pending, if they still have
// their pre-multi-user shape, with a username column and uniqueness per
// user. SQLite can't change a UNIQUE constraint in place, so each table is
// renamed, recreated and refilled; existing rows get the empty username,
// which AdoptLegacyData later assigns to the first user.
func rebuildLegacyTables(db *sql.DB) error {
	for _, t := range []struct{ name, columns string }{
		{"pending", pendingColumns},
		{"catalog", catalogColumns},
	} {
		var exists int
		if err := db.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name=?`, t.name).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			continue // fresh database: the schema creates it right
		}
		if has, err := hasColumn(db, t.name, "username"); err != nil || has {
			if err != nil {
				return err
			}
			continue
		}

		// Bring a very old table up to the current columns first, so the
		// copy below can name them all.
		if t.name == "pending" {
			for _, col := range []string{"error_stage TEXT", "stage TEXT", "stage_detail TEXT", "stage_progress REAL", "stage_output TEXT",
				"candidates_json TEXT", "neighbors_json TEXT", "date_options_json TEXT", "prompts_json TEXT"} {
				if _, err := db.Exec(`ALTER TABLE pending ADD COLUMN ` + col); err != nil && !strings.Contains(err.Error(), "duplicate column") {
					return err
				}
			}
		} else if _, err := db.Exec(`ALTER TABLE catalog ADD COLUMN doc_type TEXT`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}

		tx, err := db.Begin()
		if err != nil {
			return err
		}
		stmts := []string{
			`ALTER TABLE ` + t.name + ` RENAME TO ` + t.name + `_legacy`,
		}
		for _, s := range stmts {
			if _, err := tx.Exec(s); err != nil {
				tx.Rollback()
				return err
			}
		}
		// Create just this table from the schema text.
		if _, err := tx.Exec(tableDDL(t.name)); err != nil {
			tx.Rollback()
			return err
		}
		if _, err := tx.Exec(`INSERT INTO ` + t.name + ` (username, ` + t.columns + `) SELECT '', ` + t.columns + ` FROM ` + t.name + `_legacy`); err != nil {
			tx.Rollback()
			return err
		}
		if _, err := tx.Exec(`DROP TABLE ` + t.name + `_legacy`); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// tableDDL extracts the CREATE TABLE statement for name from schema.
func tableDDL(name string) string {
	marker := "CREATE TABLE IF NOT EXISTS " + name + " ("
	start := strings.Index(schema, marker)
	end := strings.Index(schema[start:], "\n);") + start + len("\n);")
	return schema[start:end]
}

// --- catalog ---

// CatalogEntry is one document (new or already filed) known to the index.
type CatalogEntry struct {
	ID              int64
	Path            string // relative to the user's archive folder
	Dir             string
	Filename        string
	DocType         string // best-effort guess; "" if never determined
	ContentText     string
	Embedding       []byte
	EmbeddingSource string
}

func (d *DB) CatalogCount(user string) (int, error) {
	var n int
	err := d.QueryRow(`SELECT COUNT(1) FROM catalog WHERE username = ?`, user).Scan(&n)
	return n, err
}

// CatalogSize is how many bytes the user's index holds: the paths, read
// text and embeddings of their catalog entries (SQLite's own page and
// b-tree overhead is not counted, so the file on disk is somewhat larger).
func (d *DB) CatalogSize(user string) (int64, error) {
	var n int64
	err := d.QueryRow(`SELECT COALESCE(SUM(
		LENGTH(CAST(path AS BLOB)) + LENGTH(CAST(dir AS BLOB)) + LENGTH(CAST(filename AS BLOB)) +
		COALESCE(LENGTH(CAST(doc_type AS BLOB)), 0) + COALESCE(LENGTH(CAST(content_text AS BLOB)), 0) +
		COALESCE(LENGTH(embedding), 0) + LENGTH(CAST(embedding_source AS BLOB))
	), 0) FROM catalog WHERE username = ?`, user).Scan(&n)
	return n, err
}

func (d *DB) CatalogHasPath(user, path string) (bool, error) {
	var n int
	err := d.QueryRow(`SELECT COUNT(1) FROM catalog WHERE username = ? AND path = ?`, user, path).Scan(&n)
	return n > 0, err
}

// CatalogEmbeddingSource reports whether path is already catalogued and,
// if so, which kind of embedding it currently has ("path" or "content").
func (d *DB) CatalogEmbeddingSource(user, path string) (source string, exists bool, err error) {
	err = d.QueryRow(`SELECT embedding_source FROM catalog WHERE username = ? AND path = ?`, user, path).Scan(&source)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return source, true, nil
}

func (d *DB) InsertCatalogEntry(user string, e CatalogEntry) error {
	// doc_type is only ever known for a document that's actually passed
	// through the pipeline (see suggest.GuessDocType); index.Sync's
	// path<->content embedding upgrades don't know it, so an upsert with an
	// empty DocType must not clobber a value set earlier.
	_, err := d.Exec(`
		INSERT INTO catalog (username, path, dir, filename, doc_type, content_text, embedding, embedding_source, indexed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(username, path) DO UPDATE SET
			dir=excluded.dir,
			filename=excluded.filename,
			doc_type=COALESCE(NULLIF(excluded.doc_type, ''), catalog.doc_type),
			content_text=excluded.content_text,
			embedding=excluded.embedding,
			embedding_source=excluded.embedding_source,
			indexed_at=excluded.indexed_at`,
		user, e.Path, e.Dir, e.Filename, e.DocType, e.ContentText, e.Embedding, e.EmbeddingSource, time.Now().UTC())
	return err
}

func (d *DB) AllCatalogEntries(user string) ([]CatalogEntry, error) {
	rows, err := d.Query(`SELECT id, path, dir, filename, doc_type, content_text, embedding, embedding_source FROM catalog WHERE username = ?`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []CatalogEntry
	for rows.Next() {
		var e CatalogEntry
		var docType, contentText sql.NullString
		if err := rows.Scan(&e.ID, &e.Path, &e.Dir, &e.Filename, &docType, &contentText, &e.Embedding, &e.EmbeddingSource); err != nil {
			return nil, err
		}
		e.DocType = docType.String
		e.ContentText = contentText.String
		out = append(out, e)
	}
	return out, rows.Err()
}

// CatalogSources maps every catalogued path of the user to the kind of
// embedding it has ("path" or "content"), without loading the embeddings.
func (d *DB) CatalogSources(user string) (map[string]string, error) {
	rows, err := d.Query(`SELECT path, embedding_source FROM catalog WHERE username = ?`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var path, source string
		if err := rows.Scan(&path, &source); err != nil {
			return nil, err
		}
		out[path] = source
	}
	return out, rows.Err()
}

// DeleteCatalogPaths forgets the given catalogued paths of the user.
func (d *DB) DeleteCatalogPaths(user string, paths []string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, p := range paths {
		if _, err := tx.Exec(`DELETE FROM catalog WHERE username = ? AND path = ?`, user, p); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ClearCatalog forgets the user's indexed archive, e.g. when they point the
// archive at a different folder (the old paths mean nothing there).
func (d *DB) ClearCatalog(user string) error {
	_, err := d.Exec(`DELETE FROM catalog WHERE username = ?`, user)
	return err
}

// --- index state ---

// IndexStop is a user's stopped — or paused — indexing.
type IndexStop struct {
	Stopped bool
	Paused  bool // the run was paused, not stopped: it is started again paused
	Full    bool // the stopped (or paused) run was re-indexing everything
	At      time.Time
}

// SetIndexStopped records that the user stopped indexing (a full re-index if
// full), so it is not restarted on its own.
func (d *DB) SetIndexStopped(user string, full bool) error {
	return d.setIndexState(user, "stopped", full)
}

// SetIndexPaused records that the user paused indexing (a full re-index if
// full), so that after a restart it is started again paused, not running.
func (d *DB) SetIndexPaused(user string, full bool) error {
	return d.setIndexState(user, "paused", full)
}

func (d *DB) setIndexState(user, state string, full bool) error {
	mode := "missing"
	if full {
		mode = "full"
	}
	_, err := d.Exec(`INSERT INTO index_state (username, mode, stopped_at, state) VALUES (?, ?, ?, ?)
		ON CONFLICT(username) DO UPDATE SET mode = excluded.mode, stopped_at = excluded.stopped_at, state = excluded.state`,
		user, mode, time.Now().UTC(), state)
	return err
}

// ClearIndexStopped forgets a stop or a pause, once the user starts (or
// resumes) indexing again.
func (d *DB) ClearIndexStopped(user string) error {
	_, err := d.Exec(`DELETE FROM index_state WHERE username = ?`, user)
	return err
}

// IndexStopped says whether the user's indexing is stopped or paused.
func (d *DB) IndexStopped(user string) (IndexStop, error) {
	var mode, state string
	var at time.Time
	err := d.QueryRow(`SELECT mode, stopped_at, state FROM index_state WHERE username = ?`, user).Scan(&mode, &at, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return IndexStop{}, nil
	}
	if err != nil {
		return IndexStop{}, err
	}
	paused := state == "paused"
	return IndexStop{Stopped: !paused, Paused: paused, Full: mode == "full", At: at}, nil
}

// --- pending ---

// PendingItem is a scanned document awaiting the user's review.
type PendingItem struct {
	ID                int64
	SourcePath        string // relative to the user's upload folder
	ExtractedText     string
	DocType           string
	DocDate           string
	Summary           string
	SuggestedDir      string
	SuggestedFilename string
	CandidatesJSON    string // JSON-encoded []suggest.DirCandidate, the top candidate directories
	NeighborsJSON     string // JSON-encoded []suggest.NeighborInfo, the most similar archived documents
	DateOptionsJSON   string // JSON-encoded []suggest.DateOption, the dates the user can pick for the filename
	PromptsJSON       string // JSON-encoded []suggest.Prompt, every prompt sent to a language model for this item
	Rationale         string
	Confidence        float64
	ThumbnailPNG      []byte
	Status            string
	Error             string
	ErrorStage        string  // which pipeline stage failed: extract, embed, catalog, suggest
	Stage             string  // while Status == "processing": which stage is currently running
	StageDetail       string  // free-form progress within Stage, e.g. "140 tokens generated (12s)"
	StageProgress     float64 // 0.0-1.0 approximate completion within Stage, for a progress bar
	StageOutput       string  // model response text accumulated so far within Stage, for a live "Details" view
	CreatedAt         time.Time
	AcceptedPath      string // once accepted: where the file went, relative to the archive (what Undo moves back)
	CorrectionID      int64  // once accepted: the correction that decision created (0 if none)
}

// MarkProcessing records that a file has been picked up and is actively
// being worked on, before any slow model calls happen — so it shows up in
// the review queue immediately instead of being invisible until the whole
// pipeline (which can take anywhere from seconds to a couple of minutes on
// CPU) finishes. A later InsertPending call for the same source_path
// (success or error) overwrites this once real results exist.
func (d *DB) MarkProcessing(user, sourcePath string) (int64, error) {
	res, err := d.Exec(`
		INSERT INTO pending (username, source_path, extracted_text, status, error, error_stage, stage, stage_detail, stage_progress, stage_output, created_at)
		VALUES (?, ?, '', 'processing', '', '', '', '', 0, '', ?)
		ON CONFLICT(username, source_path) DO UPDATE SET
			status='processing',
			error='',
			error_stage='',
			stage='',
			stage_detail='',
			stage_progress=0,
			stage_output='',
			created_at=excluded.created_at,
			resolved_at=NULL`,
		user, sourcePath, time.Now().UTC())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// SetStage records which pipeline stage a processing item is currently in,
// plus free-form progress text, an approximate completion fraction
// (0.0-1.0), and the model's response text accumulated so far — so the
// review queue can show that the file is actively being worked on, roughly
// how far along, and (via a "Details" view) the output being written live,
// rather than just "processing" with nothing further. It only takes effect
// while the item is still in the "processing" status, so a stray update
// racing with the pipeline's final result (success or error) can't
// resurrect a finished item.
func (d *DB) SetStage(user, sourcePath, stage, detail string, progress float64, output string) error {
	_, err := d.Exec(`UPDATE pending SET stage = ?, stage_detail = ?, stage_progress = ?, stage_output = ? WHERE username = ? AND source_path = ? AND status = 'processing'`,
		stage, detail, progress, output, user, sourcePath)
	return err
}

func (d *DB) InsertPending(user string, p PendingItem) (int64, error) {
	status := "pending"
	if p.Error != "" {
		status = "error"
	}
	res, err := d.Exec(`
		INSERT INTO pending (username, source_path, extracted_text, doc_type, doc_date, summary,
			suggested_dir, suggested_filename, candidates_json, neighbors_json, date_options_json, prompts_json, rationale, confidence, thumbnail_png, status, error, error_stage,
			stage, stage_detail, stage_progress, stage_output, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', 0, '', ?)
		ON CONFLICT(username, source_path) DO UPDATE SET
			extracted_text=excluded.extracted_text,
			doc_type=excluded.doc_type,
			doc_date=excluded.doc_date,
			summary=excluded.summary,
			suggested_dir=excluded.suggested_dir,
			suggested_filename=excluded.suggested_filename,
			candidates_json=excluded.candidates_json,
			neighbors_json=excluded.neighbors_json,
			date_options_json=excluded.date_options_json,
			prompts_json=excluded.prompts_json,
			rationale=excluded.rationale,
			confidence=excluded.confidence,
			thumbnail_png=excluded.thumbnail_png,
			status=excluded.status,
			error=excluded.error,
			error_stage=excluded.error_stage,
			stage='',
			stage_detail='',
			stage_progress=0,
			stage_output='',
			created_at=excluded.created_at,
			resolved_at=NULL`,
		user, p.SourcePath, p.ExtractedText, p.DocType, p.DocDate, p.Summary,
		p.SuggestedDir, p.SuggestedFilename, p.CandidatesJSON, p.NeighborsJSON, p.DateOptionsJSON, p.PromptsJSON, p.Rationale, p.Confidence, p.ThumbnailPNG, status, p.Error, p.ErrorStage, time.Now().UTC())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// PendingIDByPath returns the id of the user's pending row for sourcePath.
func (d *DB) PendingIDByPath(user, sourcePath string) (int64, error) {
	var id int64
	err := d.QueryRow(`SELECT id FROM pending WHERE username = ? AND source_path = ?`, user, sourcePath).Scan(&id)
	return id, err
}

// PendingStatus returns the status of the user's pending row for
// sourcePath, or "" if there is none.
func (d *DB) PendingStatus(user, sourcePath string) (string, error) {
	var status string
	err := d.QueryRow(`SELECT status FROM pending WHERE username = ? AND source_path = ?`, user, sourcePath).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return status, err
}

const pendingSelect = `
	SELECT id, source_path, extracted_text, doc_type, doc_date, summary,
		suggested_dir, suggested_filename, candidates_json, neighbors_json, date_options_json, prompts_json, rationale, confidence, status, error, error_stage,
		stage, stage_detail, stage_progress, stage_output, created_at, accepted_path, correction_id
	FROM pending`

type rowScanner interface{ Scan(dest ...any) error }

func scanPending(row rowScanner) (PendingItem, error) {
	var p PendingItem
	var extractedText, docType, docDate, summary, dir, filename, candidatesJSON, neighborsJSON, dateOptionsJSON, promptsJSON, rationale, errStr, errStage, stage, stageDetail, stageOutput, acceptedPath sql.NullString
	var confidence, stageProgress sql.NullFloat64
	var correctionID sql.NullInt64
	if err := row.Scan(&p.ID, &p.SourcePath, &extractedText, &docType, &docDate, &summary,
		&dir, &filename, &candidatesJSON, &neighborsJSON, &dateOptionsJSON, &promptsJSON, &rationale, &confidence, &p.Status, &errStr, &errStage,
		&stage, &stageDetail, &stageProgress, &stageOutput, &p.CreatedAt, &acceptedPath, &correctionID); err != nil {
		return p, err
	}
	p.AcceptedPath = acceptedPath.String
	p.CorrectionID = correctionID.Int64
	p.ExtractedText = extractedText.String
	p.DocType, p.DocDate, p.Summary = docType.String, docDate.String, summary.String
	p.SuggestedDir, p.SuggestedFilename, p.Rationale = dir.String, filename.String, rationale.String
	p.CandidatesJSON = candidatesJSON.String
	p.NeighborsJSON = neighborsJSON.String
	p.DateOptionsJSON = dateOptionsJSON.String
	p.PromptsJSON = promptsJSON.String
	p.Confidence = confidence.Float64
	p.Error = errStr.String
	p.ErrorStage = errStage.String
	p.Stage, p.StageDetail = stage.String, stageDetail.String
	p.StageProgress = stageProgress.Float64
	p.StageOutput = stageOutput.String
	return p, nil
}

// PendingCounts returns how many of the user's pending rows are in each
// status ("processing", "pending", "error", "rejected", "accepted"), without
// loading them: for the counts the UI shows in its navigation.
func (d *DB) PendingCounts(user string) (map[string]int, error) {
	rows, err := d.Query(`SELECT status, COUNT(1) FROM pending WHERE username = ? GROUP BY status`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, err
		}
		out[status] = n
	}
	return out, rows.Err()
}

func (d *DB) PendingByStatus(user, status string) ([]PendingItem, error) {
	rows, err := d.Query(pendingSelect+` WHERE username = ? AND status = ? ORDER BY created_at ASC`, user, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PendingItem
	for rows.Next() {
		p, err := scanPending(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PendingByID returns the user's pending item; another user's id is simply
// "not found".
func (d *DB) PendingByID(user string, id int64) (*PendingItem, error) {
	p, err := scanPending(d.QueryRow(pendingSelect+` WHERE username = ? AND id = ?`, user, id))
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (d *DB) PendingThumbnail(user string, id int64) ([]byte, error) {
	var png []byte
	err := d.QueryRow(`SELECT thumbnail_png FROM pending WHERE username = ? AND id = ?`, user, id).Scan(&png)
	return png, err
}

// SetPendingThumbnail replaces the list thumbnail of one of the user's queue
// items, after its first page was deleted.
func (d *DB) SetPendingThumbnail(user string, id int64, png []byte) error {
	_, err := d.Exec(`UPDATE pending SET thumbnail_png = ? WHERE username = ? AND id = ?`, png, user, id)
	return err
}

func (d *DB) ResolvePending(user string, id int64, status string) error {
	_, err := d.Exec(`UPDATE pending SET status = ?, resolved_at = ? WHERE username = ? AND id = ?`, status, time.Now().UTC(), user, id)
	return err
}

// DeletePending forgets one of the user's queue items for good, once its
// file has been deleted. Only items waiting for a decision (ready, failed or
// set aside) go: one being read would be written back by the pipeline, and an
// accepted one stands for a file in the archive. It reports whether a row was
// deleted.
func (d *DB) DeletePending(user string, id int64) (bool, error) {
	res, err := d.Exec(`DELETE FROM pending WHERE username = ? AND id = ? AND status IN ('pending', 'error', 'rejected')`, user, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ClearPending forgets the user's pending items that were never resolved —
// used when the upload folder changes, since their source files are not in
// the new folder.
func (d *DB) ClearPending(user string) error {
	_, err := d.Exec(`DELETE FROM pending WHERE username = ? AND status IN ('pending', 'processing', 'error')`, user)
	return err
}

// --- accepted documents and undo ---

// MarkAccepted records that the user accepted the item and the file now lives
// at acceptedPath in their archive, and which correction that created, so
// Undo can put everything back.
func (d *DB) MarkAccepted(user string, id int64, acceptedPath string, correctionID int64) error {
	var corr any
	if correctionID != 0 {
		corr = correctionID
	}
	_, err := d.Exec(`UPDATE pending SET status = 'accepted', accepted_path = ?, correction_id = ?, resolved_at = ? WHERE username = ? AND id = ?`,
		acceptedPath, corr, time.Now().UTC(), user, id)
	return err
}

// AcceptedItem is a document docifier moved into the archive, as listed for
// undoing.
type AcceptedItem struct {
	ID           int64
	SourcePath   string // the name it had in the upload folder
	AcceptedPath string // where it is now, relative to the archive
	DocType      string
	DocDate      string
	Summary      string
	Confidence   float64 // how sure the suggestion was, 0..1
	AcceptedAt   time.Time
}

// AcceptedItems lists the user's accepted documents, newest first, plus how
// many there are in all (that match). Only those whose destination was
// recorded can be undone, so older ones (accepted before that was recorded)
// are not listed. A non-empty query keeps the documents in which every word
// of it appears in the original name, the destination, the type, the date
// or the summary (ignoring case).
func (d *DB) AcceptedItems(user, query string, limit, offset int) ([]AcceptedItem, int, error) {
	where := `username = ? AND status = 'accepted' AND accepted_path != ''`
	args := []any{user}
	for _, word := range strings.Fields(query) {
		like := "%" + likeEscaper.Replace(word) + "%"
		where += ` AND (source_path LIKE ? ESCAPE '\' OR accepted_path LIKE ? ESCAPE '\' OR COALESCE(doc_type, '') LIKE ? ESCAPE '\'
			OR COALESCE(doc_date, '') LIKE ? ESCAPE '\' OR COALESCE(summary, '') LIKE ? ESCAPE '\')`
		args = append(args, like, like, like, like, like)
	}
	var total int
	if err := d.QueryRow(`SELECT COUNT(1) FROM pending WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := d.Query(`
		SELECT id, source_path, accepted_path, doc_type, doc_date, summary, confidence, resolved_at
		FROM pending WHERE `+where+`
		ORDER BY resolved_at DESC, id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var out []AcceptedItem
	for rows.Next() {
		var it AcceptedItem
		var docType, docDate, summary sql.NullString
		var confidence sql.NullFloat64
		var at sql.NullTime
		if err := rows.Scan(&it.ID, &it.SourcePath, &it.AcceptedPath, &docType, &docDate, &summary, &confidence, &at); err != nil {
			return nil, 0, err
		}
		it.DocType, it.DocDate, it.Summary = docType.String, docDate.String, summary.String
		it.Confidence, it.AcceptedAt = confidence.Float64, at.Time
		out = append(out, it)
	}
	return out, total, rows.Err()
}

// likeEscaper makes a search word match literally in a LIKE ... ESCAPE '\'.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// UndoAccepted takes back an accepted item after its file has been moved
// out of the archive again: the item goes back into the review queue with
// its suggestion, its catalog entry and the correction it created are
// removed, all together or not at all. It reports whether the item was
// still accepted.
func (d *DB) UndoAccepted(user string, id int64, acceptedPath string, correctionID int64) (bool, error) {
	tx, err := d.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`UPDATE pending SET status = 'pending', accepted_path = '', correction_id = NULL, resolved_at = NULL WHERE username = ? AND id = ? AND status = 'accepted'`, user, id)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	if _, err := tx.Exec(`DELETE FROM catalog WHERE username = ? AND path = ?`, user, acceptedPath); err != nil {
		return false, err
	}
	if correctionID != 0 {
		if _, err := tx.Exec(`DELETE FROM corrections WHERE username = ? AND id = ?`, user, correctionID); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// --- corrections ---

func (d *DB) InsertCorrection(user, extractedText, docType, suggestedDir, suggestedFilename, finalDir, finalFilename string, embedding []byte) (int64, error) {
	res, err := d.Exec(`
		INSERT INTO corrections (username, extracted_text, doc_type, suggested_dir, suggested_filename, final_dir, final_filename, embedding, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		user, extractedText, docType, suggestedDir, suggestedFilename, finalDir, finalFilename, embedding, time.Now().UTC())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Correction is a past user decision, used as a few-shot example.
type Correction struct {
	FinalDir      string
	FinalFilename string
	DocType       string
	ExtractedText string
	Embedding     []byte
}

func (d *DB) AllCorrections(user string) ([]Correction, error) {
	rows, err := d.Query(`SELECT final_dir, final_filename, doc_type, extracted_text, embedding FROM corrections WHERE username = ?`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Correction
	for rows.Next() {
		var c Correction
		var docType, text sql.NullString
		if err := rows.Scan(&c.FinalDir, &c.FinalFilename, &docType, &text, &c.Embedding); err != nil {
			return nil, err
		}
		c.DocType = docType.String
		c.ExtractedText = text.String
		out = append(out, c)
	}
	return out, rows.Err()
}

// --- user settings ---

// Folder is one upload or archive folder: on the server ("local", Path is a
// server path) or in the user's ownCloud ("owncloud", Path relative to the
// WebDAV URL). With several folders in a list each is shown under its Name.
type Folder struct {
	Kind string
	Path string
	Name string
}

// Folder roles.
const (
	RoleUpload  = "upload"
	RoleArchive = "archive"
)

// UserSettings is where one user's scans arrive and where their archives
// are: any number of folders each, plus the ownCloud connection the ownCloud
// ones share. No folders means "not configured yet".
type UserSettings struct {
	Uploads  []Folder
	Archives []Folder

	OwnCloudURL         string
	OwnCloudUser        string
	OwnCloudPasswordEnc string // encrypted, see the secret package
}

// Configured reports whether there is at least one folder of each kind.
func (s UserSettings) Configured() bool {
	return len(s.Uploads) > 0 && len(s.Archives) > 0
}

// UsesOwnCloud reports whether any folder lives in ownCloud.
func (s UserSettings) UsesOwnCloud() bool {
	for _, f := range append(append([]Folder(nil), s.Uploads...), s.Archives...) {
		if f.Kind == "owncloud" {
			return true
		}
	}
	return false
}

// GetUserSettings returns the user's settings, or a zero value if they have
// not saved any yet.
func (d *DB) GetUserSettings(user string) (UserSettings, error) {
	var s UserSettings
	var upKind, upPath, arKind, arPath string
	err := d.QueryRow(`
		SELECT upload_kind, upload_path, archive_kind, archive_path, owncloud_url, owncloud_user, owncloud_password_enc
		FROM user_settings WHERE username = ?`, user).
		Scan(&upKind, &upPath, &arKind, &arPath, &s.OwnCloudURL, &s.OwnCloudUser, &s.OwnCloudPasswordEnc)
	if err == sql.ErrNoRows {
		return UserSettings{}, nil
	}
	if err != nil {
		return UserSettings{}, err
	}

	rows, err := d.Query(`SELECT role, kind, path, name FROM user_folders WHERE username = ? ORDER BY role, position`, user)
	if err != nil {
		return UserSettings{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var role string
		var f Folder
		if err := rows.Scan(&role, &f.Kind, &f.Path, &f.Name); err != nil {
			return UserSettings{}, err
		}
		if role == RoleUpload {
			s.Uploads = append(s.Uploads, f)
		} else {
			s.Archives = append(s.Archives, f)
		}
	}
	if err := rows.Err(); err != nil {
		return UserSettings{}, err
	}

	// From the time of one folder of each: nothing saved in the new form yet.
	if len(s.Uploads) == 0 && upKind != "" {
		s.Uploads = []Folder{{Kind: upKind, Path: upPath}}
	}
	if len(s.Archives) == 0 && arKind != "" {
		s.Archives = []Folder{{Kind: arKind, Path: arPath}}
	}
	return s, nil
}

// TextLayer reports whether the user has docifier give scans that arrive in
// their inbox an invisible OCR text layer, written into the file itself.
// Off unless they turned it on. It is kept apart from the folders, so
// saving those leaves it as it is.
func (d *DB) TextLayer(user string) (bool, error) {
	var on bool
	err := d.QueryRow(`SELECT text_layer FROM user_settings WHERE username = ?`, user).Scan(&on)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return on, err
}

// SetTextLayer turns the text layer (see TextLayer) on or off for the user.
func (d *DB) SetTextLayer(user string, on bool) error {
	_, err := d.Exec(`
		INSERT INTO user_settings (username, text_layer, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(username) DO UPDATE SET text_layer=excluded.text_layer, updated_at=excluded.updated_at`,
		user, on, time.Now().UTC())
	return err
}

func (d *DB) SaveUserSettings(user string, s UserSettings) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`
		INSERT INTO user_settings (username, upload_kind, upload_path, archive_kind, archive_path, owncloud_url, owncloud_user, owncloud_password_enc, updated_at)
		VALUES (?, '', '', '', '', ?, ?, ?, ?)
		ON CONFLICT(username) DO UPDATE SET
			upload_kind='', upload_path='', archive_kind='', archive_path='',
			owncloud_url=excluded.owncloud_url,
			owncloud_user=excluded.owncloud_user,
			owncloud_password_enc=excluded.owncloud_password_enc,
			updated_at=excluded.updated_at`,
		user, s.OwnCloudURL, s.OwnCloudUser, s.OwnCloudPasswordEnc, time.Now().UTC()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM user_folders WHERE username = ?`, user); err != nil {
		return err
	}
	for role, list := range map[string][]Folder{RoleUpload: s.Uploads, RoleArchive: s.Archives} {
		for i, f := range list {
			if _, err := tx.Exec(`INSERT INTO user_folders (username, role, position, kind, path, name) VALUES (?, ?, ?, ?, ?, ?)`,
				user, role, i, f.Kind, f.Path, f.Name); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// --- keeping stored paths valid when the folders change ---

// A Remap turns a stored path into the path of the same file under a new set
// of folders; ok is false when the folder it was in is gone (see
// storage.NewRemap).
type Remap func(path string) (newPath string, ok bool)

// remapRow is one stored path, found during a remap.
type remapRow struct {
	id   int64
	path string
}

// twoPhaseUpdate renames the given rows (id -> new path) in a transaction
// without ever tripping over a UNIQUE constraint half way: every row first
// gets a temporary name, then its final one (a row's new path can be another
// row's old one, as when "x.pdf" becomes "A/x.pdf" next to an existing
// folder "A").
func twoPhaseUpdate(tx *sql.Tx, table, column string, final map[int64]string, after func(id int64, newPath string) error) error {
	for id := range final {
		if _, err := tx.Exec(fmt.Sprintf(`UPDATE %s SET %s = ? WHERE id = ?`, table, column), fmt.Sprintf("\x00moving:%d", id), id); err != nil {
			return err
		}
	}
	for id, p := range final {
		if _, err := tx.Exec(fmt.Sprintf(`UPDATE %s SET %s = ? WHERE id = ?`, table, column), p, id); err != nil {
			return err
		}
		if after != nil {
			if err := after(id, p); err != nil {
				return err
			}
		}
	}
	return nil
}

// RemapCatalog updates the user's catalog after their archive folders
// changed: entries keep their embeddings (no re-reading of documents) under
// their new paths, and entries of folders that are gone are dropped.
func (d *DB) RemapCatalog(user string, archive Remap) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`SELECT id, path FROM catalog WHERE username = ?`, user)
	if err != nil {
		return err
	}
	var all []remapRow
	for rows.Next() {
		var r remapRow
		if err := rows.Scan(&r.id, &r.path); err != nil {
			rows.Close()
			return err
		}
		all = append(all, r)
	}
	rows.Close()

	final := map[int64]string{}
	for _, r := range all {
		np, ok := archive(r.path)
		if !ok || np == "" {
			if _, err := tx.Exec(`DELETE FROM catalog WHERE id = ?`, r.id); err != nil {
				return err
			}
			continue
		}
		if np != r.path {
			final[r.id] = np
		}
	}
	err = twoPhaseUpdate(tx, "catalog", "path", final, func(id int64, np string) error {
		_, err := tx.Exec(`UPDATE catalog SET dir = ? WHERE id = ?`, stdpath.Dir(np), id)
		return err
	})
	if err != nil {
		return err
	}
	return tx.Commit()
}

// RemapPending updates the user's review queue after their folders changed:
// the paths of source files (upload folders), of where accepted files went
// and of the suggested folders (archive folders). Items whose upload folder is
// gone are dropped; a destination or suggestion in an archive that is gone is
// cleared.
func (d *DB) RemapPending(user string, upload, archive Remap) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	type item struct {
		id                     int64
		source, accepted, sdir string
	}
	rows, err := tx.Query(`SELECT id, source_path, COALESCE(accepted_path, ''), COALESCE(suggested_dir, '') FROM pending WHERE username = ?`, user)
	if err != nil {
		return err
	}
	var all []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.source, &it.accepted, &it.sdir); err != nil {
			rows.Close()
			return err
		}
		all = append(all, it)
	}
	rows.Close()

	finalSource := map[int64]string{}
	for _, it := range all {
		ns, ok := upload(it.source)
		if !ok || ns == "" {
			if _, err := tx.Exec(`DELETE FROM pending WHERE id = ?`, it.id); err != nil {
				return err
			}
			continue
		}
		if ns != it.source {
			finalSource[it.id] = ns
		}

		na := ""
		if it.accepted != "" {
			if p, ok := archive(it.accepted); ok {
				na = p
			}
		}
		nd := it.sdir
		if p, ok := archive(it.sdir); ok {
			nd = p
		} else if it.sdir != "" {
			nd = ""
		}
		if na != it.accepted || nd != it.sdir {
			if _, err := tx.Exec(`UPDATE pending SET accepted_path = ?, suggested_dir = ? WHERE id = ?`, na, nd, it.id); err != nil {
				return err
			}
		}
	}
	if err := twoPhaseUpdate(tx, "pending", "source_path", finalSource, nil); err != nil {
		return err
	}
	return tx.Commit()
}

// RemapCorrections updates the user's past corrections (the few-shot
// examples) after their archive folders changed; corrections that pointed into
// a folder that is gone are dropped. The suggested folder is renamed the same
// way, so a suggestion that was kept still matches the final folder (see
// SuggestionQualityOf); one in an archive that is gone is left as it was.
func (d *DB) RemapCorrections(user string, archive Remap) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	type row struct {
		id         int64
		final, sug string
	}
	rows, err := tx.Query(`SELECT id, final_dir, COALESCE(suggested_dir, '') FROM corrections WHERE username = ?`, user)
	if err != nil {
		return err
	}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.final, &r.sug); err != nil {
			rows.Close()
			return err
		}
		all = append(all, r)
	}
	rows.Close()

	for _, r := range all {
		np, ok := archive(r.final)
		if !ok {
			if _, err := tx.Exec(`DELETE FROM corrections WHERE id = ?`, r.id); err != nil {
				return err
			}
			continue
		}
		if np == "" {
			np = "."
		}
		ns := r.sug
		if r.sug != "" {
			if p, ok := archive(r.sug); ok {
				if p == "" {
					p = "."
				}
				ns = p
			}
		}
		if np != r.final || ns != r.sug {
			if _, err := tx.Exec(`UPDATE corrections SET final_dir = ?, suggested_dir = ? WHERE id = ?`, np, ns, r.id); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// --- migration from the single-user version ---

// AdoptLegacyData hands everything the single-user version stored — its
// folders, catalog, review queue and corrections — to user, so an upgrade
// loses nothing. Paths that were absolute server paths become relative to
// the old upload and archive folders, which are now that user's settings.
// It does nothing when there is no legacy data, so it is safe to call on
// every start. It reports whether anything was adopted.
func (d *DB) AdoptLegacyData(user string) (bool, error) {
	var legacyRows int
	for _, table := range []string{"catalog", "pending", "corrections"} {
		var n int
		if err := d.QueryRow(`SELECT COUNT(1) FROM ` + table + ` WHERE username = ''`).Scan(&n); err != nil {
			return false, err
		}
		legacyRows += n
	}

	var uploadDir, archiveDir string
	err := d.QueryRow(`SELECT upload_dir, archive_dir FROM settings WHERE id = 1`).Scan(&uploadDir, &archiveDir)
	if err != nil && err != sql.ErrNoRows {
		return false, err
	}
	haveLegacySettings := err == nil && (uploadDir != "" || archiveDir != "")

	if legacyRows == 0 && !haveLegacySettings {
		return false, nil
	}

	tx, err := d.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	if haveLegacySettings {
		// Don't overwrite settings the user has already made themselves.
		var existing, folders int
		if err := tx.QueryRow(`SELECT COUNT(1) FROM user_settings WHERE username = ?`, user).Scan(&existing); err != nil {
			return false, err
		}
		if err := tx.QueryRow(`SELECT COUNT(1) FROM user_folders WHERE username = ?`, user).Scan(&folders); err != nil {
			return false, err
		}
		if existing == 0 && folders == 0 {
			// Stored in the one-folder-each columns; GetUserSettings reads
			// them as the first folder of each kind.
			upKind, arKind := "", ""
			if uploadDir != "" {
				upKind = "local"
			}
			if archiveDir != "" {
				arKind = "local"
			}
			if _, err := tx.Exec(`INSERT INTO user_settings (username, upload_kind, upload_path, archive_kind, archive_path, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
				user, upKind, uploadDir, arKind, archiveDir, time.Now().UTC()); err != nil {
				return false, err
			}
		}
		if _, err := tx.Exec(`DELETE FROM settings WHERE id = 1`); err != nil {
			return false, err
		}
	}

	if uploadDir != "" {
		prefix := strings.TrimSuffix(uploadDir, "/") + "/"
		if _, err := tx.Exec(`UPDATE pending SET source_path = substr(source_path, ?) WHERE username = '' AND substr(source_path, 1, ?) = ?`,
			len(prefix)+1, len(prefix), prefix); err != nil {
			return false, err
		}
	}
	if archiveDir != "" {
		prefix := strings.TrimSuffix(archiveDir, "/") + "/"
		if _, err := tx.Exec(`UPDATE catalog SET path = substr(path, ?) WHERE username = '' AND substr(path, 1, ?) = ?`,
			len(prefix)+1, len(prefix), prefix); err != nil {
			return false, err
		}
	}

	for _, table := range []string{"catalog", "pending", "corrections"} {
		if _, err := tx.Exec(`UPDATE `+table+` SET username = ? WHERE username = ''`, user); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}
