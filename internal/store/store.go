// Package store wraps the local SQLite database: the archive catalog used
// for retrieval, the pending-review queue, and accepted corrections used as
// feedback examples for future suggestions.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const schema = `
CREATE TABLE IF NOT EXISTS catalog (
	id                INTEGER PRIMARY KEY AUTOINCREMENT,
	path              TEXT NOT NULL UNIQUE,
	dir               TEXT NOT NULL,
	filename          TEXT NOT NULL,
	doc_type          TEXT,
	content_text      TEXT,
	embedding         BLOB,
	embedding_source  TEXT NOT NULL DEFAULT 'path',
	indexed_at        DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS pending (
	id                  INTEGER PRIMARY KEY AUTOINCREMENT,
	source_path         TEXT NOT NULL UNIQUE,
	extracted_text      TEXT,
	doc_type            TEXT,
	doc_date            TEXT,
	summary             TEXT,
	suggested_dir       TEXT,
	suggested_filename  TEXT,
	candidates_json     TEXT,
	neighbors_json      TEXT,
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
	resolved_at         DATETIME
);

CREATE TABLE IF NOT EXISTS corrections (
	id                  INTEGER PRIMARY KEY AUTOINCREMENT,
	extracted_text      TEXT,
	doc_type            TEXT,
	suggested_dir       TEXT,
	suggested_filename  TEXT,
	final_dir           TEXT NOT NULL,
	final_filename      TEXT NOT NULL,
	embedding           BLOB,
	created_at          DATETIME NOT NULL
);

-- Single-row table (id is always 1): the app's live, UI-editable
-- configuration. CLI flags only seed this on the very first run; once a row
-- exists here, it's authoritative.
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

func Open(path string) (*DB, error) {
	// A single connection avoids SQLITE_BUSY from concurrent writers; this
	// app is single-user and low-throughput, so serializing is fine.
	db, err := sql.Open("sqlite3", path+"?_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}

	// Lightweight migration for databases created before error_stage
	// existed: CREATE TABLE IF NOT EXISTS above is a no-op on an existing
	// table, so add the column explicitly. SQLite has no "ADD COLUMN IF
	// NOT EXISTS" old enough to rely on, so just ignore "already there".
	if _, err := db.Exec(`ALTER TABLE pending ADD COLUMN error_stage TEXT`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, fmt.Errorf("migrate pending.error_stage: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE pending ADD COLUMN stage TEXT`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, fmt.Errorf("migrate pending.stage: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE pending ADD COLUMN stage_detail TEXT`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, fmt.Errorf("migrate pending.stage_detail: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE pending ADD COLUMN stage_progress REAL`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, fmt.Errorf("migrate pending.stage_progress: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE pending ADD COLUMN stage_output TEXT`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, fmt.Errorf("migrate pending.stage_output: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE settings ADD COLUMN ocr_host TEXT NOT NULL DEFAULT ''`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, fmt.Errorf("migrate settings.ocr_host: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE pending ADD COLUMN candidates_json TEXT`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, fmt.Errorf("migrate pending.candidates_json: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE pending ADD COLUMN neighbors_json TEXT`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, fmt.Errorf("migrate pending.neighbors_json: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE catalog ADD COLUMN doc_type TEXT`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, fmt.Errorf("migrate catalog.doc_type: %w", err)
	}

	return &DB{db}, nil
}

// CatalogEntry is one document (new or already filed) known to the index.
type CatalogEntry struct {
	ID              int64
	Path            string
	Dir             string
	Filename        string
	DocType         string // best-effort guess; "" if never determined
	ContentText     string
	Embedding       []byte
	EmbeddingSource string
}

func (d *DB) CatalogCount() (int, error) {
	var n int
	err := d.QueryRow(`SELECT COUNT(1) FROM catalog`).Scan(&n)
	return n, err
}

func (d *DB) CatalogHasPath(path string) (bool, error) {
	var n int
	err := d.QueryRow(`SELECT COUNT(1) FROM catalog WHERE path = ?`, path).Scan(&n)
	return n > 0, err
}

// CatalogEmbeddingSource reports whether path is already catalogued and,
// if so, which kind of embedding it currently has ("path" or "content").
func (d *DB) CatalogEmbeddingSource(path string) (source string, exists bool, err error) {
	err = d.QueryRow(`SELECT embedding_source FROM catalog WHERE path = ?`, path).Scan(&source)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return source, true, nil
}

func (d *DB) InsertCatalogEntry(e CatalogEntry) error {
	// doc_type is only ever known for a document that's actually passed
	// through the pipeline (see suggest.GuessDocType); index.Sync's
	// path<->content embedding upgrades don't know it, so an upsert with an
	// empty DocType must not clobber a value set earlier.
	_, err := d.Exec(`
		INSERT INTO catalog (path, dir, filename, doc_type, content_text, embedding, embedding_source, indexed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET
			dir=excluded.dir,
			filename=excluded.filename,
			doc_type=COALESCE(NULLIF(excluded.doc_type, ''), catalog.doc_type),
			content_text=excluded.content_text,
			embedding=excluded.embedding,
			embedding_source=excluded.embedding_source,
			indexed_at=excluded.indexed_at`,
		e.Path, e.Dir, e.Filename, e.DocType, e.ContentText, e.Embedding, e.EmbeddingSource, time.Now().UTC())
	return err
}

func (d *DB) AllCatalogEntries() ([]CatalogEntry, error) {
	rows, err := d.Query(`SELECT id, path, dir, filename, doc_type, content_text, embedding, embedding_source FROM catalog`)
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

// PendingItem is a scanned document awaiting the user's review.
type PendingItem struct {
	ID                int64
	SourcePath        string
	ExtractedText     string
	DocType           string
	DocDate           string
	Summary           string
	SuggestedDir      string
	SuggestedFilename string
	CandidatesJSON    string // JSON-encoded []suggest.DirCandidate, the top candidate directories
	NeighborsJSON     string // JSON-encoded []suggest.NeighborInfo, the most similar archived documents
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
}

// MarkProcessing records that a file has been picked up and is actively
// being worked on, before any slow model calls happen — so it shows up in
// the review queue immediately instead of being invisible until the whole
// pipeline (which can take anywhere from seconds to a couple of minutes on
// CPU) finishes. A later InsertPending call for the same source_path
// (success or error) overwrites this once real results exist.
func (d *DB) MarkProcessing(sourcePath string) (int64, error) {
	res, err := d.Exec(`
		INSERT INTO pending (source_path, extracted_text, status, error, error_stage, stage, stage_detail, stage_progress, stage_output, created_at)
		VALUES (?, '', 'processing', '', '', '', '', 0, '', ?)
		ON CONFLICT(source_path) DO UPDATE SET
			status='processing',
			error='',
			error_stage='',
			stage='',
			stage_detail='',
			stage_progress=0,
			stage_output='',
			created_at=excluded.created_at,
			resolved_at=NULL`,
		sourcePath, time.Now().UTC())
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
func (d *DB) SetStage(sourcePath, stage, detail string, progress float64, output string) error {
	_, err := d.Exec(`UPDATE pending SET stage = ?, stage_detail = ?, stage_progress = ?, stage_output = ? WHERE source_path = ? AND status = 'processing'`,
		stage, detail, progress, output, sourcePath)
	return err
}

func (d *DB) InsertPending(p PendingItem) (int64, error) {
	status := "pending"
	if p.Error != "" {
		status = "error"
	}
	res, err := d.Exec(`
		INSERT INTO pending (source_path, extracted_text, doc_type, doc_date, summary,
			suggested_dir, suggested_filename, candidates_json, neighbors_json, rationale, confidence, thumbnail_png, status, error, error_stage,
			stage, stage_detail, stage_progress, stage_output, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', 0, '', ?)
		ON CONFLICT(source_path) DO UPDATE SET
			extracted_text=excluded.extracted_text,
			doc_type=excluded.doc_type,
			doc_date=excluded.doc_date,
			summary=excluded.summary,
			suggested_dir=excluded.suggested_dir,
			suggested_filename=excluded.suggested_filename,
			candidates_json=excluded.candidates_json,
			neighbors_json=excluded.neighbors_json,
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
		p.SourcePath, p.ExtractedText, p.DocType, p.DocDate, p.Summary,
		p.SuggestedDir, p.SuggestedFilename, p.CandidatesJSON, p.NeighborsJSON, p.Rationale, p.Confidence, p.ThumbnailPNG, status, p.Error, p.ErrorStage, time.Now().UTC())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// PendingStatus returns the status of the pending row for sourcePath, or ""
// if there is none.
func (d *DB) PendingStatus(sourcePath string) (string, error) {
	var status string
	err := d.QueryRow(`SELECT status FROM pending WHERE source_path = ?`, sourcePath).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return status, err
}

func (d *DB) PendingByStatus(status string) ([]PendingItem, error) {
	rows, err := d.Query(`
		SELECT id, source_path, extracted_text, doc_type, doc_date, summary,
			suggested_dir, suggested_filename, candidates_json, neighbors_json, rationale, confidence, status, error, error_stage,
			stage, stage_detail, stage_progress, stage_output, created_at
		FROM pending WHERE status = ? ORDER BY created_at ASC`, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PendingItem
	for rows.Next() {
		var p PendingItem
		var extractedText, docType, docDate, summary, dir, filename, candidatesJSON, neighborsJSON, rationale, errStr, errStage, stage, stageDetail, stageOutput sql.NullString
		var confidence, stageProgress sql.NullFloat64
		if err := rows.Scan(&p.ID, &p.SourcePath, &extractedText, &docType, &docDate, &summary,
			&dir, &filename, &candidatesJSON, &neighborsJSON, &rationale, &confidence, &p.Status, &errStr, &errStage,
			&stage, &stageDetail, &stageProgress, &stageOutput, &p.CreatedAt); err != nil {
			return nil, err
		}
		p.ExtractedText = extractedText.String
		p.DocType, p.DocDate, p.Summary = docType.String, docDate.String, summary.String
		p.SuggestedDir, p.SuggestedFilename, p.Rationale = dir.String, filename.String, rationale.String
		p.CandidatesJSON = candidatesJSON.String
		p.NeighborsJSON = neighborsJSON.String
		p.Confidence = confidence.Float64
		p.Error = errStr.String
		p.ErrorStage = errStage.String
		p.Stage, p.StageDetail = stage.String, stageDetail.String
		p.StageProgress = stageProgress.Float64
		p.StageOutput = stageOutput.String
		out = append(out, p)
	}
	return out, rows.Err()
}

func (d *DB) PendingByID(id int64) (*PendingItem, error) {
	var p PendingItem
	var extractedText, docType, docDate, summary, dir, filename, candidatesJSON, neighborsJSON, rationale, errStr, errStage, stage, stageDetail, stageOutput sql.NullString
	var confidence, stageProgress sql.NullFloat64
	err := d.QueryRow(`
		SELECT id, source_path, extracted_text, doc_type, doc_date, summary,
			suggested_dir, suggested_filename, candidates_json, neighbors_json, rationale, confidence, status, error, error_stage,
			stage, stage_detail, stage_progress, stage_output, created_at
		FROM pending WHERE id = ?`, id).Scan(
		&p.ID, &p.SourcePath, &extractedText, &docType, &docDate, &summary,
		&dir, &filename, &candidatesJSON, &neighborsJSON, &rationale, &confidence, &p.Status, &errStr, &errStage,
		&stage, &stageDetail, &stageProgress, &stageOutput, &p.CreatedAt)
	if err != nil {
		return nil, err
	}
	p.ExtractedText = extractedText.String
	p.DocType, p.DocDate, p.Summary = docType.String, docDate.String, summary.String
	p.SuggestedDir, p.SuggestedFilename, p.Rationale = dir.String, filename.String, rationale.String
	p.CandidatesJSON = candidatesJSON.String
	p.NeighborsJSON = neighborsJSON.String
	p.Confidence = confidence.Float64
	p.Error = errStr.String
	p.ErrorStage = errStage.String
	p.Stage, p.StageDetail = stage.String, stageDetail.String
	p.StageProgress = stageProgress.Float64
	p.StageOutput = stageOutput.String
	return &p, nil
}

func (d *DB) PendingThumbnail(id int64) ([]byte, error) {
	var png []byte
	err := d.QueryRow(`SELECT thumbnail_png FROM pending WHERE id = ?`, id).Scan(&png)
	return png, err
}

func (d *DB) ResolvePending(id int64, status string) error {
	_, err := d.Exec(`UPDATE pending SET status = ?, resolved_at = ? WHERE id = ?`, status, time.Now().UTC(), id)
	return err
}

func (d *DB) InsertCorrection(extractedText, docType, suggestedDir, suggestedFilename, finalDir, finalFilename string, embedding []byte) error {
	_, err := d.Exec(`
		INSERT INTO corrections (extracted_text, doc_type, suggested_dir, suggested_filename, final_dir, final_filename, embedding, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		extractedText, docType, suggestedDir, suggestedFilename, finalDir, finalFilename, embedding, time.Now().UTC())
	return err
}

// Correction is a past user decision, used as a few-shot example.
type Correction struct {
	FinalDir      string
	FinalFilename string
	DocType       string
	ExtractedText string
	Embedding     []byte
}

func (d *DB) AllCorrections() ([]Correction, error) {
	rows, err := d.Query(`SELECT final_dir, final_filename, doc_type, extracted_text, embedding FROM corrections`)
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

// Settings is the app's live, user-editable configuration: where documents
// come from and go, and which Ollama models to use. Zero values mean
// "not configured yet".
type Settings struct {
	UploadDir   string
	ArchiveDir  string
	OllamaHost  string
	OCRHost     string
	VisionModel string
	EmbedModel  string
}

// Configured reports whether the two required paths have been set, either
// via flags on first run or through the settings UI.
func (s Settings) Configured() bool {
	return s.UploadDir != "" && s.ArchiveDir != ""
}

// GetSettings returns the current settings row, or a zero Settings if none
// has been saved yet (fresh install, no flags given).
func (d *DB) GetSettings() (Settings, error) {
	var s Settings
	err := d.QueryRow(`SELECT upload_dir, archive_dir, ollama_host, ocr_host, vision_model, embed_model FROM settings WHERE id = 1`).
		Scan(&s.UploadDir, &s.ArchiveDir, &s.OllamaHost, &s.OCRHost, &s.VisionModel, &s.EmbedModel)
	if err == sql.ErrNoRows {
		return Settings{}, nil
	}
	return s, err
}

// SaveSettings upserts the single settings row.
func (d *DB) SaveSettings(s Settings) error {
	_, err := d.Exec(`
		INSERT INTO settings (id, upload_dir, archive_dir, ollama_host, ocr_host, vision_model, embed_model, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			upload_dir=excluded.upload_dir,
			archive_dir=excluded.archive_dir,
			ollama_host=excluded.ollama_host,
			ocr_host=excluded.ocr_host,
			vision_model=excluded.vision_model,
			embed_model=excluded.embed_model,
			updated_at=excluded.updated_at`,
		s.UploadDir, s.ArchiveDir, s.OllamaHost, s.OCRHost, s.VisionModel, s.EmbedModel, time.Now().UTC())
	return err
}
