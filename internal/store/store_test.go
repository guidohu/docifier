package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func openTestDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestPendingStatus(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if got, err := db.PendingStatus("/nope.pdf"); err != nil || got != "" {
		t.Errorf("unknown path: got (%q, %v), want empty", got, err)
	}
	id, err := db.InsertPending(PendingItem{SourcePath: "/a.pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := db.PendingStatus("/a.pdf"); got != "pending" {
		t.Errorf("got %q, want pending", got)
	}
	if err := db.ResolvePending(id, "rejected"); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.PendingStatus("/a.pdf"); got != "rejected" {
		t.Errorf("got %q, want rejected", got)
	}
}

func TestCatalogInsertAndQuery(t *testing.T) {
	db := openTestDB(t)

	has, err := db.CatalogHasPath("/archive/foo.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if has {
		t.Fatal("expected no entry yet")
	}

	if err := db.InsertCatalogEntry(CatalogEntry{
		Path: "/archive/foo.pdf", Dir: "Finance", Filename: "foo.pdf",
		Embedding: []byte{1, 2, 3, 4}, EmbeddingSource: "path",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}

	has, err = db.CatalogHasPath("/archive/foo.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if !has {
		t.Fatal("expected entry to exist after insert")
	}

	all, err := db.AllCatalogEntries()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Filename != "foo.pdf" {
		t.Fatalf("unexpected catalog contents: %+v", all)
	}

	// Upsert on conflict should update, not duplicate.
	if err := db.InsertCatalogEntry(CatalogEntry{
		Path: "/archive/foo.pdf", Dir: "Finance/2026", Filename: "foo.pdf",
		Embedding: []byte{9, 9, 9, 9}, EmbeddingSource: "content",
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	all, err = db.AllCatalogEntries()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Fatalf("expected upsert to keep a single row, got %d", len(all))
	}
	if all[0].Dir != "Finance/2026" || all[0].EmbeddingSource != "content" {
		t.Fatalf("upsert did not update row: %+v", all[0])
	}
}

// TestCatalogUpsertPreservesDocTypeWhenNotProvided guards index.Sync's
// path<->content embedding upgrades: Sync never knows a document's type
// (no LLM classification runs there), so re-upserting an entry with an
// empty DocType must not erase a type set earlier (e.g. by the accept
// flow after a pipeline run guessed one via retrieval).
func TestCatalogUpsertPreservesDocTypeWhenNotProvided(t *testing.T) {
	db := openTestDB(t)

	if err := db.InsertCatalogEntry(CatalogEntry{
		Path: "/archive/foo.pdf", Dir: "Finance", Filename: "foo.pdf", DocType: "invoice",
		Embedding: []byte{1, 2, 3, 4}, EmbeddingSource: "content",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}

	// Simulate a later Sync upgrade pass, which re-upserts with no DocType.
	if err := db.InsertCatalogEntry(CatalogEntry{
		Path: "/archive/foo.pdf", Dir: "Finance", Filename: "foo.pdf", DocType: "",
		Embedding: []byte{9, 9, 9, 9}, EmbeddingSource: "content",
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	all, err := db.AllCatalogEntries()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].DocType != "invoice" {
		t.Fatalf("expected DocType preserved across an upsert with no new value, got %+v", all)
	}
}

func TestCatalogEmbeddingSource(t *testing.T) {
	db := openTestDB(t)

	_, exists, err := db.CatalogEmbeddingSource("/archive/foo.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("expected no entry yet")
	}

	if err := db.InsertCatalogEntry(CatalogEntry{
		Path: "/archive/foo.pdf", Dir: "Finance", Filename: "foo.pdf",
		Embedding: []byte{1, 2, 3, 4}, EmbeddingSource: "path",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}

	source, exists, err := db.CatalogEmbeddingSource("/archive/foo.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if !exists || source != "path" {
		t.Fatalf("expected source %q, got %q (exists=%v)", "path", source, exists)
	}
}

func TestPendingCandidatesJSONRoundTrip(t *testing.T) {
	db := openTestDB(t)

	const candidates = `[{"dir":"_Family","score":0.91,"count":3},{"dir":"_Guido","score":0.88,"count":2}]`
	id, err := db.InsertPending(PendingItem{
		SourcePath: "/upload/scan1.pdf", SuggestedDir: "_Family", SuggestedFilename: "2026-01-01_doc.pdf",
		CandidatesJSON: candidates,
	})
	if err != nil {
		t.Fatalf("insert pending: %v", err)
	}

	got, err := db.PendingByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.CandidatesJSON != candidates {
		t.Fatalf("expected candidates_json to round-trip via PendingByID, got %q", got.CandidatesJSON)
	}

	list, err := db.PendingByStatus("pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].CandidatesJSON != candidates {
		t.Fatalf("expected candidates_json to round-trip via PendingByStatus, got %+v", list)
	}
}

func TestPendingNeighborsJSONRoundTrip(t *testing.T) {
	db := openTestDB(t)

	const neighbors = `[{"path":"_Family/20250325_Umzugsservice.pdf","score":1}]`
	id, err := db.InsertPending(PendingItem{SourcePath: "/upload/scan1.pdf", NeighborsJSON: neighbors})
	if err != nil {
		t.Fatalf("insert pending: %v", err)
	}

	got, err := db.PendingByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.NeighborsJSON != neighbors {
		t.Fatalf("expected neighbors_json to round-trip via PendingByID, got %q", got.NeighborsJSON)
	}

	list, err := db.PendingByStatus("pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].NeighborsJSON != neighbors {
		t.Fatalf("expected neighbors_json to round-trip via PendingByStatus, got %+v", list)
	}
}

func TestPendingLifecycle(t *testing.T) {
	db := openTestDB(t)

	id, err := db.InsertPending(PendingItem{
		SourcePath: "/upload/scan1.pdf", DocType: "invoice",
		SuggestedDir: "Finance/Invoices", SuggestedFilename: "2026-01-01_Acme.pdf",
		Confidence: 0.8,
	})
	if err != nil {
		t.Fatalf("insert pending: %v", err)
	}

	pending, err := db.PendingByStatus("pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].ID != id {
		t.Fatalf("expected one pending item with id %d, got %+v", id, pending)
	}

	got, err := db.PendingByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.SuggestedFilename != "2026-01-01_Acme.pdf" {
		t.Fatalf("unexpected pending item: %+v", got)
	}

	if err := db.ResolvePending(id, "accepted"); err != nil {
		t.Fatal(err)
	}

	pending, err = db.PendingByStatus("pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("expected no pending items after resolving, got %d", len(pending))
	}

	accepted, err := db.PendingByStatus("accepted")
	if err != nil {
		t.Fatal(err)
	}
	if len(accepted) != 1 {
		t.Fatalf("expected one accepted item, got %d", len(accepted))
	}
}

func TestInsertPendingWithErrorGetsErrorStatus(t *testing.T) {
	db := openTestDB(t)

	id, err := db.InsertPending(PendingItem{
		SourcePath: "/upload/broken.pdf",
		Error:      "vision model: connection refused",
	})
	if err != nil {
		t.Fatalf("insert pending: %v", err)
	}

	item, err := db.PendingByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != "error" {
		t.Errorf("expected status %q for an item with an error, got %q", "error", item.Status)
	}

	pending, err := db.PendingByStatus("pending")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pending {
		if p.ID == id {
			t.Fatalf("errored item %d should not appear in the pending queue", id)
		}
	}

	errored, err := db.PendingByStatus("error")
	if err != nil {
		t.Fatal(err)
	}
	if len(errored) != 1 || errored[0].ID != id {
		t.Fatalf("expected errored item in the error queue, got %+v", errored)
	}
}

func TestPendingUpsertBySourcePathResetsStatus(t *testing.T) {
	db := openTestDB(t)

	id, err := db.InsertPending(PendingItem{SourcePath: "/upload/scan1.pdf", Error: "boom"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ResolvePending(id, "error"); err != nil {
		t.Fatal(err)
	}

	// Reprocessing the same source path (e.g. a retry) should upsert in
	// place and come back as pending again.
	id2, err := db.InsertPending(PendingItem{SourcePath: "/upload/scan1.pdf", DocType: "invoice"})
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id {
		t.Fatalf("expected upsert to reuse row id %d, got %d", id, id2)
	}

	item, err := db.PendingByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != "pending" {
		t.Fatalf("expected status reset to pending, got %q", item.Status)
	}
}

func TestCorrections(t *testing.T) {
	db := openTestDB(t)

	if err := db.InsertCorrection("some invoice text", "invoice", "Finance", "guess.pdf", "Finance/Invoices", "2026-01-01_Acme.pdf", []byte{1, 2, 3, 4}); err != nil {
		t.Fatalf("insert correction: %v", err)
	}

	all, err := db.AllCorrections()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Fatalf("expected one correction, got %d", len(all))
	}
	if all[0].FinalDir != "Finance/Invoices" || all[0].FinalFilename != "2026-01-01_Acme.pdf" {
		t.Fatalf("unexpected correction: %+v", all[0])
	}
	if all[0].DocType != "invoice" {
		t.Fatalf("expected DocType to round-trip, got %q", all[0].DocType)
	}
}

func TestErrorStageRoundTrip(t *testing.T) {
	db := openTestDB(t)

	id, err := db.InsertPending(PendingItem{
		SourcePath: "/upload/a.pdf", Error: "ollama returned an empty response", ErrorStage: "extract",
	})
	if err != nil {
		t.Fatal(err)
	}

	byID, err := db.PendingByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if byID.ErrorStage != "extract" {
		t.Errorf("PendingByID: expected ErrorStage %q, got %q", "extract", byID.ErrorStage)
	}

	errored, err := db.PendingByStatus("error")
	if err != nil {
		t.Fatal(err)
	}
	if len(errored) != 1 || errored[0].ErrorStage != "extract" {
		t.Fatalf("PendingByStatus: expected ErrorStage %q, got %+v", "extract", errored)
	}
}

// TestOpenMigratesDatabaseMissingErrorStageColumn guards the upgrade path
// for anyone with an existing database from before error_stage existed:
// CREATE TABLE IF NOT EXISTS is a no-op against an already-existing table,
// so without an explicit migration, Open would succeed but every query
// touching error_stage would fail against that old table.
func TestOpenMigratesDatabaseMissingErrorStageColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")

	oldDB, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	const oldSchema = `
	CREATE TABLE pending (
		id                  INTEGER PRIMARY KEY AUTOINCREMENT,
		source_path         TEXT NOT NULL UNIQUE,
		extracted_text      TEXT,
		doc_type            TEXT,
		doc_date            TEXT,
		summary             TEXT,
		suggested_dir       TEXT,
		suggested_filename  TEXT,
		rationale           TEXT,
		confidence          REAL,
		thumbnail_png       BLOB,
		status              TEXT NOT NULL DEFAULT 'pending',
		error               TEXT,
		created_at          DATETIME NOT NULL,
		resolved_at         DATETIME
	);`
	if _, err := oldDB.Exec(oldSchema); err != nil {
		t.Fatal(err)
	}
	if err := oldDB.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open on a pre-error_stage database should migrate, not fail: %v", err)
	}
	defer db.Close()

	id, err := db.InsertPending(PendingItem{SourcePath: "/upload/a.pdf", Error: "boom", ErrorStage: "embed"})
	if err != nil {
		t.Fatalf("insert after migration: %v", err)
	}
	got, err := db.PendingByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.ErrorStage != "embed" {
		t.Errorf("expected ErrorStage %q after migration, got %q", "embed", got.ErrorStage)
	}
}

func TestMarkProcessingIsVisibleBeforeResultsExist(t *testing.T) {
	db := openTestDB(t)

	id, err := db.MarkProcessing("/upload/a.pdf")
	if err != nil {
		t.Fatal(err)
	}

	item, err := db.PendingByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != "processing" {
		t.Errorf("expected status processing, got %q", item.Status)
	}

	processing, err := db.PendingByStatus("processing")
	if err != nil {
		t.Fatal(err)
	}
	if len(processing) != 1 || processing[0].SourcePath != "/upload/a.pdf" {
		t.Fatalf("expected the item in the processing list, got %+v", processing)
	}
}

// TestMarkProcessingThenInsertPendingTransitionsStatus guards the full
// real-world sequence: a file is marked processing the instant it's picked
// up (so it's visible immediately), then overwritten once the pipeline
// actually finishes — it must end up in exactly one status, not both.
func TestMarkProcessingThenInsertPendingTransitionsStatus(t *testing.T) {
	db := openTestDB(t)

	if _, err := db.MarkProcessing("/upload/a.pdf"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.InsertPending(PendingItem{SourcePath: "/upload/a.pdf", DocType: "invoice"}); err != nil {
		t.Fatal(err)
	}

	processing, err := db.PendingByStatus("processing")
	if err != nil {
		t.Fatal(err)
	}
	if len(processing) != 0 {
		t.Errorf("expected nothing left in processing once results land, got %+v", processing)
	}

	pending, err := db.PendingByStatus("pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].DocType != "invoice" {
		t.Fatalf("expected the finished item in pending, got %+v", pending)
	}
}

// TestMarkProcessingClearsStaleErrorOnRetry guards the retry path: marking
// a previously-failed item as processing again must clear its old
// error/stage, so a slow second attempt doesn't still show the first
// attempt's failure while it's running.
func TestMarkProcessingClearsStaleErrorOnRetry(t *testing.T) {
	db := openTestDB(t)

	if _, err := db.InsertPending(PendingItem{SourcePath: "/upload/a.pdf", Error: "boom", ErrorStage: "extract"}); err != nil {
		t.Fatal(err)
	}

	id, err := db.MarkProcessing("/upload/a.pdf")
	if err != nil {
		t.Fatal(err)
	}

	item, err := db.PendingByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != "processing" || item.Error != "" || item.ErrorStage != "" {
		t.Errorf("expected a clean processing state, got status=%q error=%q stage=%q", item.Status, item.Error, item.ErrorStage)
	}
}

// TestSetStageUpdatesWhileProcessing guards the "busy and making progress"
// feature: each pipeline stage (extract/embed/catalog/suggest) and
// in-stage detail (e.g. tokens generated) must become visible on the
// processing item as the pipeline moves through it.
func TestSetStageUpdatesWhileProcessing(t *testing.T) {
	db := openTestDB(t)

	id, err := db.MarkProcessing("/upload/a.pdf")
	if err != nil {
		t.Fatal(err)
	}

	if err := db.SetStage("/upload/a.pdf", "extract", "140 tokens generated (12s)", 0.5, `{"full_text": "partial...`); err != nil {
		t.Fatal(err)
	}

	item, err := db.PendingByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if item.Stage != "extract" || item.StageDetail != "140 tokens generated (12s)" {
		t.Errorf("unexpected stage state: %+v", item)
	}
	if item.StageProgress != 0.5 {
		t.Errorf("expected StageProgress 0.5, got %v", item.StageProgress)
	}
	if item.StageOutput != `{"full_text": "partial...` {
		t.Errorf("expected the streamed output text, got %q", item.StageOutput)
	}
}

// TestSetStageDoesNotResurrectFinishedItem guards against a race where a
// stage update from a Generate call still in flight arrives after the
// pipeline has already recorded a result (success or error) for the same
// source_path — it must not overwrite the final state.
func TestSetStageDoesNotResurrectFinishedItem(t *testing.T) {
	db := openTestDB(t)

	if _, err := db.MarkProcessing("/upload/a.pdf"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.InsertPending(PendingItem{SourcePath: "/upload/a.pdf", DocType: "invoice"}); err != nil {
		t.Fatal(err)
	}

	if err := db.SetStage("/upload/a.pdf", "suggest", "stale update", 0.9, "stale output"); err != nil {
		t.Fatal(err)
	}

	pending, err := db.PendingByStatus("pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Stage != "" {
		t.Fatalf("expected the finished item untouched by a late stage update, got %+v", pending)
	}
}
