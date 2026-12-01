package store

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const alice = "alice"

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

	if got, err := db.PendingStatus(alice, "/nope.pdf"); err != nil || got != "" {
		t.Errorf("unknown path: got (%q, %v), want empty", got, err)
	}
	id, err := db.InsertPending(alice, PendingItem{SourcePath: "/a.pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := db.PendingStatus(alice, "/a.pdf"); got != "pending" {
		t.Errorf("got %q, want pending", got)
	}
	if err := db.ResolvePending(alice, id, "rejected"); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.PendingStatus(alice, "/a.pdf"); got != "rejected" {
		t.Errorf("got %q, want rejected", got)
	}
}

func TestCatalogInsertAndQuery(t *testing.T) {
	db := openTestDB(t)

	has, err := db.CatalogHasPath(alice, "/archive/foo.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if has {
		t.Fatal("expected no entry yet")
	}

	if err := db.InsertCatalogEntry(alice, CatalogEntry{
		Path: "/archive/foo.pdf", Dir: "Finance", Filename: "foo.pdf",
		Embedding: []byte{1, 2, 3, 4}, EmbeddingSource: "path",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}

	has, err = db.CatalogHasPath(alice, "/archive/foo.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if !has {
		t.Fatal("expected entry to exist after insert")
	}

	all, err := db.AllCatalogEntries(alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Filename != "foo.pdf" {
		t.Fatalf("unexpected catalog contents: %+v", all)
	}

	// Upsert on conflict should update, not duplicate.
	if err := db.InsertCatalogEntry(alice, CatalogEntry{
		Path: "/archive/foo.pdf", Dir: "Finance/2026", Filename: "foo.pdf",
		Embedding: []byte{9, 9, 9, 9}, EmbeddingSource: "content",
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	all, err = db.AllCatalogEntries(alice)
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

	if err := db.InsertCatalogEntry(alice, CatalogEntry{
		Path: "/archive/foo.pdf", Dir: "Finance", Filename: "foo.pdf", DocType: "invoice",
		Embedding: []byte{1, 2, 3, 4}, EmbeddingSource: "content",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}

	// Simulate a later Sync upgrade pass, which re-upserts with no DocType.
	if err := db.InsertCatalogEntry(alice, CatalogEntry{
		Path: "/archive/foo.pdf", Dir: "Finance", Filename: "foo.pdf", DocType: "",
		Embedding: []byte{9, 9, 9, 9}, EmbeddingSource: "content",
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	all, err := db.AllCatalogEntries(alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].DocType != "invoice" {
		t.Fatalf("expected DocType preserved across an upsert with no new value, got %+v", all)
	}
}

func TestCatalogEmbeddingSource(t *testing.T) {
	db := openTestDB(t)

	_, exists, err := db.CatalogEmbeddingSource(alice, "/archive/foo.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("expected no entry yet")
	}

	if err := db.InsertCatalogEntry(alice, CatalogEntry{
		Path: "/archive/foo.pdf", Dir: "Finance", Filename: "foo.pdf",
		Embedding: []byte{1, 2, 3, 4}, EmbeddingSource: "path",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}

	source, exists, err := db.CatalogEmbeddingSource(alice, "/archive/foo.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if !exists || source != "path" {
		t.Fatalf("expected source %q, got %q (exists=%v)", "path", source, exists)
	}
}

func TestPendingCandidatesJSONRoundTrip(t *testing.T) {
	db := openTestDB(t)

	const candidates = `[{"dir":"_Family","score":0.91,"count":3},{"dir":"_Alex","score":0.88,"count":2}]`
	id, err := db.InsertPending(alice, PendingItem{
		SourcePath: "/upload/scan1.pdf", SuggestedDir: "_Family", SuggestedFilename: "2026-01-01_doc.pdf",
		CandidatesJSON: candidates,
	})
	if err != nil {
		t.Fatalf("insert pending: %v", err)
	}

	got, err := db.PendingByID(alice, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.CandidatesJSON != candidates {
		t.Fatalf("expected candidates_json to round-trip via PendingByID, got %q", got.CandidatesJSON)
	}

	list, err := db.PendingByStatus(alice, "pending")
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
	id, err := db.InsertPending(alice, PendingItem{SourcePath: "/upload/scan1.pdf", NeighborsJSON: neighbors})
	if err != nil {
		t.Fatalf("insert pending: %v", err)
	}

	got, err := db.PendingByID(alice, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.NeighborsJSON != neighbors {
		t.Fatalf("expected neighbors_json to round-trip via PendingByID, got %q", got.NeighborsJSON)
	}

	list, err := db.PendingByStatus(alice, "pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].NeighborsJSON != neighbors {
		t.Fatalf("expected neighbors_json to round-trip via PendingByStatus, got %+v", list)
	}
}

func TestPendingLifecycle(t *testing.T) {
	db := openTestDB(t)

	id, err := db.InsertPending(alice, PendingItem{
		SourcePath: "/upload/scan1.pdf", DocType: "invoice",
		SuggestedDir: "Finance/Invoices", SuggestedFilename: "2026-01-01_Acme.pdf",
		Confidence: 0.8,
	})
	if err != nil {
		t.Fatalf("insert pending: %v", err)
	}

	pending, err := db.PendingByStatus(alice, "pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].ID != id {
		t.Fatalf("expected one pending item with id %d, got %+v", id, pending)
	}

	got, err := db.PendingByID(alice, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.SuggestedFilename != "2026-01-01_Acme.pdf" {
		t.Fatalf("unexpected pending item: %+v", got)
	}

	if err := db.ResolvePending(alice, id, "accepted"); err != nil {
		t.Fatal(err)
	}

	pending, err = db.PendingByStatus(alice, "pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("expected no pending items after resolving, got %d", len(pending))
	}

	accepted, err := db.PendingByStatus(alice, "accepted")
	if err != nil {
		t.Fatal(err)
	}
	if len(accepted) != 1 {
		t.Fatalf("expected one accepted item, got %d", len(accepted))
	}
}

func TestInsertPendingWithErrorGetsErrorStatus(t *testing.T) {
	db := openTestDB(t)

	id, err := db.InsertPending(alice, PendingItem{
		SourcePath: "/upload/broken.pdf",
		Error:      "vision model: connection refused",
	})
	if err != nil {
		t.Fatalf("insert pending: %v", err)
	}

	item, err := db.PendingByID(alice, id)
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != "error" {
		t.Errorf("expected status %q for an item with an error, got %q", "error", item.Status)
	}

	pending, err := db.PendingByStatus(alice, "pending")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pending {
		if p.ID == id {
			t.Fatalf("errored item %d should not appear in the pending queue", id)
		}
	}

	errored, err := db.PendingByStatus(alice, "error")
	if err != nil {
		t.Fatal(err)
	}
	if len(errored) != 1 || errored[0].ID != id {
		t.Fatalf("expected errored item in the error queue, got %+v", errored)
	}
}

func TestPendingUpsertBySourcePathResetsStatus(t *testing.T) {
	db := openTestDB(t)

	id, err := db.InsertPending(alice, PendingItem{SourcePath: "/upload/scan1.pdf", Error: "boom"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ResolvePending(alice, id, "error"); err != nil {
		t.Fatal(err)
	}

	// Reprocessing the same source path (e.g. a retry) should upsert in
	// place and come back as pending again.
	id2, err := db.InsertPending(alice, PendingItem{SourcePath: "/upload/scan1.pdf", DocType: "invoice"})
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id {
		t.Fatalf("expected upsert to reuse row id %d, got %d", id, id2)
	}

	item, err := db.PendingByID(alice, id)
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != "pending" {
		t.Fatalf("expected status reset to pending, got %q", item.Status)
	}
}

func TestCorrections(t *testing.T) {
	db := openTestDB(t)

	if _, err := db.InsertCorrection(alice, "some invoice text", "invoice", "Finance", "guess.pdf", "Finance/Invoices", "2026-01-01_Acme.pdf", []byte{1, 2, 3, 4}); err != nil {
		t.Fatalf("insert correction: %v", err)
	}

	all, err := db.AllCorrections(alice)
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

	id, err := db.InsertPending(alice, PendingItem{
		SourcePath: "/upload/a.pdf", Error: "ollama returned an empty response", ErrorStage: "extract",
	})
	if err != nil {
		t.Fatal(err)
	}

	byID, err := db.PendingByID(alice, id)
	if err != nil {
		t.Fatal(err)
	}
	if byID.ErrorStage != "extract" {
		t.Errorf("PendingByID: expected ErrorStage %q, got %q", "extract", byID.ErrorStage)
	}

	errored, err := db.PendingByStatus(alice, "error")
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

	id, err := db.InsertPending(alice, PendingItem{SourcePath: "/upload/a.pdf", Error: "boom", ErrorStage: "embed"})
	if err != nil {
		t.Fatalf("insert after migration: %v", err)
	}
	got, err := db.PendingByID(alice, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.ErrorStage != "embed" {
		t.Errorf("expected ErrorStage %q after migration, got %q", "embed", got.ErrorStage)
	}
}

func TestMarkProcessingIsVisibleBeforeResultsExist(t *testing.T) {
	db := openTestDB(t)

	id, err := db.MarkProcessing(alice, "/upload/a.pdf")
	if err != nil {
		t.Fatal(err)
	}

	item, err := db.PendingByID(alice, id)
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != "processing" {
		t.Errorf("expected status processing, got %q", item.Status)
	}

	processing, err := db.PendingByStatus(alice, "processing")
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

	if _, err := db.MarkProcessing(alice, "/upload/a.pdf"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.InsertPending(alice, PendingItem{SourcePath: "/upload/a.pdf", DocType: "invoice"}); err != nil {
		t.Fatal(err)
	}

	processing, err := db.PendingByStatus(alice, "processing")
	if err != nil {
		t.Fatal(err)
	}
	if len(processing) != 0 {
		t.Errorf("expected nothing left in processing once results land, got %+v", processing)
	}

	pending, err := db.PendingByStatus(alice, "pending")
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

	if _, err := db.InsertPending(alice, PendingItem{SourcePath: "/upload/a.pdf", Error: "boom", ErrorStage: "extract"}); err != nil {
		t.Fatal(err)
	}

	id, err := db.MarkProcessing(alice, "/upload/a.pdf")
	if err != nil {
		t.Fatal(err)
	}

	item, err := db.PendingByID(alice, id)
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

	id, err := db.MarkProcessing(alice, "/upload/a.pdf")
	if err != nil {
		t.Fatal(err)
	}

	if err := db.SetStage(alice, "/upload/a.pdf", "extract", "140 tokens generated (12s)", 0.5, `{"full_text": "partial...`); err != nil {
		t.Fatal(err)
	}

	item, err := db.PendingByID(alice, id)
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

	if _, err := db.MarkProcessing(alice, "/upload/a.pdf"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.InsertPending(alice, PendingItem{SourcePath: "/upload/a.pdf", DocType: "invoice"}); err != nil {
		t.Fatal(err)
	}

	if err := db.SetStage(alice, "/upload/a.pdf", "suggest", "stale update", 0.9, "stale output"); err != nil {
		t.Fatal(err)
	}

	pending, err := db.PendingByStatus(alice, "pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Stage != "" {
		t.Fatalf("expected the finished item untouched by a late stage update, got %+v", pending)
	}
}

// --- multi-user ---

func TestUsersNeverSeeEachOthersData(t *testing.T) {
	db := openTestDB(t)
	const bob = "bob"

	aliceID, err := db.InsertPending(alice, PendingItem{SourcePath: "scan.pdf", DocType: "invoice", ThumbnailPNG: []byte("png")})
	if err != nil {
		t.Fatal(err)
	}
	// The same relative path for two users is two different documents.
	bobID, err := db.InsertPending(bob, PendingItem{SourcePath: "scan.pdf", DocType: "letter"})
	if err != nil {
		t.Fatal(err)
	}
	if aliceID == bobID {
		t.Fatal("the same path for two users must be two rows")
	}
	db.InsertCatalogEntry(alice, CatalogEntry{Path: "a/x.pdf", Dir: "a", Filename: "x.pdf", EmbeddingSource: "path"})
	db.InsertCatalogEntry(bob, CatalogEntry{Path: "a/x.pdf", Dir: "a", Filename: "x.pdf", EmbeddingSource: "path"})
	db.InsertCorrection(alice, "t", "invoice", "", "", "Finance", "f.pdf", nil)

	if _, err := db.PendingByID(bob, aliceID); err == nil {
		t.Error("bob must not be able to load alice's pending item by id")
	}
	if _, err := db.PendingThumbnail(bob, aliceID); err == nil {
		t.Error("bob must not be able to load alice's thumbnail")
	}
	if err := db.ResolvePending(bob, aliceID, "rejected"); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.PendingByID(alice, aliceID); got.Status != "pending" {
		t.Errorf("bob's resolve changed alice's item: status %q", got.Status)
	}

	if list, _ := db.PendingByStatus(bob, "pending"); len(list) != 1 || list[0].DocType != "letter" {
		t.Errorf("bob's list = %+v", list)
	}
	if st, _ := db.PendingStatus(bob, "scan.pdf"); st != "pending" {
		t.Errorf("bob's status = %q", st)
	}
	if n, _ := db.CatalogCount(alice); n != 1 {
		t.Errorf("alice's catalog count = %d", n)
	}
	if c, _ := db.AllCorrections(bob); len(c) != 0 {
		t.Errorf("bob sees alice's corrections: %+v", c)
	}

	db.ClearCatalog(alice)
	if n, _ := db.CatalogCount(alice); n != 0 {
		t.Error("alice's catalog should be cleared")
	}
	if n, _ := db.CatalogCount(bob); n != 1 {
		t.Error("clearing alice's catalog must not touch bob's")
	}
}

func TestClearPendingKeepsResolvedItems(t *testing.T) {
	db := openTestDB(t)
	a, _ := db.InsertPending(alice, PendingItem{SourcePath: "a.pdf"})
	b, _ := db.InsertPending(alice, PendingItem{SourcePath: "b.pdf"})
	db.MarkProcessing(alice, "c.pdf")
	db.InsertPending(alice, PendingItem{SourcePath: "d.pdf", Error: "boom"})
	db.ResolvePending(alice, b, "rejected")
	db.InsertPending("bob", PendingItem{SourcePath: "a.pdf"})

	if err := db.ClearPending(alice); err != nil {
		t.Fatal(err)
	}
	if _, err := db.PendingByID(alice, a); err == nil {
		t.Error("unresolved items should be cleared")
	}
	if _, err := db.PendingByID(alice, b); err != nil {
		t.Error("rejected items should be kept")
	}
	if list, _ := db.PendingByStatus("bob", "pending"); len(list) != 1 {
		t.Error("bob's items must be untouched")
	}
}

func TestUserSettingsRoundTripWithSeveralFolders(t *testing.T) {
	db := openTestDB(t)

	got, err := db.GetUserSettings(alice)
	if err != nil || got.Configured() {
		t.Fatalf("a new user has no settings: %+v, %v", got, err)
	}

	want := UserSettings{
		Uploads: []Folder{
			{Kind: "owncloud", Path: "Scans", Name: "Cloud scans"},
			{Kind: "local", Path: "/data/alice/upload", Name: "Desk scanner"},
		},
		Archives: []Folder{
			{Kind: "local", Path: "/data/archive", Name: "Family"},
			{Kind: "owncloud", Path: "Documents/Archive", Name: "Work"},
			{Kind: "local", Path: "/data/old", Name: "Old"},
		},
		OwnCloudURL: "https://cloud.example/remote.php/dav/files/alice/", OwnCloudUser: "alice", OwnCloudPasswordEnc: "enc:xyz",
	}
	if err := db.SaveUserSettings(alice, want); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.GetUserSettings(alice); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v (order matters)", got, want)
	}
	if !want.Configured() || !want.UsesOwnCloud() {
		t.Error("Configured/UsesOwnCloud wrong")
	}
	if got, _ := db.GetUserSettings("bob"); got.Configured() || len(got.Uploads) != 0 {
		t.Error("bob must not inherit alice's settings")
	}

	// Saving again replaces the lists (fewer folders, new order).
	want.Uploads = []Folder{{Kind: "local", Path: "/data/alice/upload", Name: "Desk scanner"}}
	want.Archives = []Folder{{Kind: "local", Path: "/data/old", Name: "Old"}, {Kind: "local", Path: "/data/archive", Name: "Family"}}
	want.OwnCloudURL, want.OwnCloudUser, want.OwnCloudPasswordEnc = "", "", ""
	if err := db.SaveUserSettings(alice, want); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.GetUserSettings(alice); !reflect.DeepEqual(got, want) || got.UsesOwnCloud() {
		t.Errorf("update failed: %+v", got)
	}
}

// What the version with one upload and one archive folder stored.
func TestOldSingleFolderSettingsAreReadAsFolders(t *testing.T) {
	db := openTestDB(t)
	_, err := db.Exec(`INSERT INTO user_settings (username, upload_kind, upload_path, archive_kind, archive_path, owncloud_url, owncloud_user, owncloud_password_enc)
		VALUES ('alice', 'local', '/data/up', 'owncloud', 'Archive', 'https://c/dav/', 'alice', 'enc')`)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := db.GetUserSettings(alice)
	want := UserSettings{
		Uploads:     []Folder{{Kind: "local", Path: "/data/up"}},
		Archives:    []Folder{{Kind: "owncloud", Path: "Archive"}},
		OwnCloudURL: "https://c/dav/", OwnCloudUser: "alice", OwnCloudPasswordEnc: "enc",
	}
	if !reflect.DeepEqual(got, want) || !got.Configured() {
		t.Errorf("got %+v, want %+v", got, want)
	}

	// The next save moves them over for good: the old columns are cleared, so
	// a folder the user later removes can't come back.
	got.Uploads[0].Name = "up"
	if err := db.SaveUserSettings(alice, got); err != nil {
		t.Fatal(err)
	}
	got.Archives = nil
	got.Uploads = []Folder{{Kind: "local", Path: "/data/up", Name: "up"}}
	db.SaveUserSettings(alice, got)
	if again, _ := db.GetUserSettings(alice); len(again.Archives) != 0 {
		t.Errorf("a removed folder came back from the old columns: %+v", again.Archives)
	}
}

// legacySingleUserDB creates a database as the single-user version left it.
func legacySingleUserDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const old = `
	CREATE TABLE catalog (
		id INTEGER PRIMARY KEY AUTOINCREMENT, path TEXT NOT NULL UNIQUE, dir TEXT NOT NULL, filename TEXT NOT NULL,
		doc_type TEXT, content_text TEXT, embedding BLOB, embedding_source TEXT NOT NULL DEFAULT 'path', indexed_at DATETIME NOT NULL);
	CREATE TABLE pending (
		id INTEGER PRIMARY KEY AUTOINCREMENT, source_path TEXT NOT NULL UNIQUE, extracted_text TEXT, doc_type TEXT, doc_date TEXT,
		summary TEXT, suggested_dir TEXT, suggested_filename TEXT, candidates_json TEXT, neighbors_json TEXT, rationale TEXT,
		confidence REAL, thumbnail_png BLOB, status TEXT NOT NULL DEFAULT 'pending', error TEXT, error_stage TEXT, stage TEXT,
		stage_detail TEXT, stage_progress REAL, stage_output TEXT, created_at DATETIME NOT NULL, resolved_at DATETIME);
	CREATE TABLE corrections (
		id INTEGER PRIMARY KEY AUTOINCREMENT, extracted_text TEXT, doc_type TEXT, suggested_dir TEXT, suggested_filename TEXT,
		final_dir TEXT NOT NULL, final_filename TEXT NOT NULL, embedding BLOB, created_at DATETIME NOT NULL);
	CREATE TABLE settings (
		id INTEGER PRIMARY KEY CHECK (id = 1), upload_dir TEXT NOT NULL DEFAULT '', archive_dir TEXT NOT NULL DEFAULT '',
		ollama_host TEXT NOT NULL DEFAULT '', ocr_host TEXT NOT NULL DEFAULT '', vision_model TEXT NOT NULL DEFAULT '',
		embed_model TEXT NOT NULL DEFAULT '', updated_at DATETIME);

	INSERT INTO settings (id, upload_dir, archive_dir) VALUES (1, '/data/upload', '/data/archive');
	INSERT INTO catalog (path, dir, filename, embedding_source, indexed_at) VALUES
		('/data/archive/Finance/20250101_Bank.pdf', 'Finance', '20250101_Bank.pdf', 'content', '2025-01-01'),
		('/elsewhere/odd.pdf', '.', 'odd.pdf', 'path', '2025-01-01');
	INSERT INTO pending (source_path, doc_type, status, created_at) VALUES
		('/data/upload/scan1.pdf', 'invoice', 'pending', '2025-01-02'),
		('/data/upload/sub/scan2.pdf', 'letter', 'rejected', '2025-01-02');
	INSERT INTO corrections (extracted_text, doc_type, final_dir, final_filename, created_at) VALUES ('t', 'invoice', 'Finance', '20250101_Bank.pdf', '2025-01-03');
	`
	if _, err := db.Exec(old); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOpenRebuildsALegacyDatabaseAndAdoptLegacyDataHandsItToTheFirstUser(t *testing.T) {
	db, err := Open(legacySingleUserDB(t))
	if err != nil {
		t.Fatalf("Open on a single-user database must migrate it: %v", err)
	}
	defer db.Close()

	// Nothing is lost by the rebuild; it just has no owner yet.
	if n, _ := db.CatalogCount(""); n != 2 {
		t.Fatalf("rebuilt catalog has %d rows, want 2", n)
	}

	adopted, err := db.AdoptLegacyData(alice)
	if err != nil || !adopted {
		t.Fatalf("AdoptLegacyData = %v, %v", adopted, err)
	}

	s, _ := db.GetUserSettings(alice)
	if len(s.Uploads) != 1 || s.Uploads[0] != (Folder{Kind: "local", Path: "/data/upload"}) ||
		len(s.Archives) != 1 || s.Archives[0] != (Folder{Kind: "local", Path: "/data/archive"}) {
		t.Errorf("legacy folders not adopted: %+v", s)
	}

	cat, _ := db.AllCatalogEntries(alice)
	paths := map[string]bool{}
	for _, e := range cat {
		paths[e.Path] = true
	}
	if !paths["Finance/20250101_Bank.pdf"] {
		t.Errorf("an absolute path inside the archive should become relative: %v", paths)
	}
	if !paths["/elsewhere/odd.pdf"] {
		t.Errorf("a path outside the archive is kept as it was: %v", paths)
	}

	pending, _ := db.PendingByStatus(alice, "pending")
	if len(pending) != 1 || pending[0].SourcePath != "scan1.pdf" || pending[0].DocType != "invoice" {
		t.Errorf("pending = %+v", pending)
	}
	rejected, _ := db.PendingByStatus(alice, "rejected")
	if len(rejected) != 1 || rejected[0].SourcePath != "sub/scan2.pdf" {
		t.Errorf("rejected = %+v", rejected)
	}
	if c, _ := db.AllCorrections(alice); len(c) != 1 {
		t.Errorf("corrections = %+v", c)
	}
	if n, _ := db.CatalogCount(""); n != 0 {
		t.Error("nothing should be left without an owner")
	}

	// A second call has nothing left to do, and must not touch later users.
	if adopted, err := db.AdoptLegacyData("bob"); err != nil || adopted {
		t.Errorf("second adoption = %v, %v; want false, nil", adopted, err)
	}
	if got, _ := db.GetUserSettings("bob"); got.Configured() {
		t.Error("bob must not receive alice's legacy settings")
	}
}

func TestAdoptLegacyDataKeepsSettingsTheUserAlreadyMade(t *testing.T) {
	db, err := Open(legacySingleUserDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	own := UserSettings{Uploads: []Folder{{Kind: "owncloud", Path: "Scans", Name: "Scans"}}, Archives: []Folder{{Kind: "owncloud", Path: "Archive", Name: "Archive"}}}
	db.SaveUserSettings(alice, own)

	if _, err := db.AdoptLegacyData(alice); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.GetUserSettings(alice); !reflect.DeepEqual(got, own) {
		t.Errorf("settings were overwritten: %+v", got)
	}
}

func TestAdoptLegacyDataOnAFreshDatabaseDoesNothing(t *testing.T) {
	db := openTestDB(t)
	if adopted, err := db.AdoptLegacyData(alice); err != nil || adopted {
		t.Errorf("got %v, %v", adopted, err)
	}
	if got, _ := db.GetUserSettings(alice); got.Configured() {
		t.Error("nothing to adopt, nothing to configure")
	}
}

func TestOpenTwiceKeepsTheMigratedData(t *testing.T) {
	path := legacySingleUserDB(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	db.AdoptLegacyData(alice)
	db.Close()

	db, err = Open(path)
	if err != nil {
		t.Fatalf("reopening a migrated database: %v", err)
	}
	defer db.Close()
	if n, _ := db.CatalogCount(alice); n != 2 {
		t.Errorf("catalog rows after reopening = %d, want 2", n)
	}
}

// --- accepted documents and undo ---

func TestAcceptedItemsListNewestFirstAndPaginate(t *testing.T) {
	db := openTestDB(t)
	var ids []int64
	for _, name := range []string{"a.pdf", "b.pdf", "c.pdf"} {
		id, _ := db.InsertPending(alice, PendingItem{SourcePath: name, DocType: "invoice", Summary: "sum " + name})
		ids = append(ids, id)
		if err := db.MarkAccepted(alice, id, "Finance/2025_"+name, 0); err != nil {
			t.Fatal(err)
		}
	}
	// Accepted before the destination was recorded: cannot be undone, not listed.
	oldID, _ := db.InsertPending(alice, PendingItem{SourcePath: "old.pdf"})
	db.ResolvePending(alice, oldID, "accepted")
	// Someone else's, and one that is still waiting.
	otherID, _ := db.InsertPending("bob", PendingItem{SourcePath: "a.pdf"})
	db.MarkAccepted("bob", otherID, "Bob/a.pdf", 0)
	db.InsertPending(alice, PendingItem{SourcePath: "waiting.pdf"})

	items, total, err := db.AcceptedItems(alice, "", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(items) != 3 {
		t.Fatalf("total %d, items %+v", total, items)
	}
	if items[0].ID != ids[2] || items[2].ID != ids[0] {
		t.Errorf("expected newest first, got %v", []int64{items[0].ID, items[1].ID, items[2].ID})
	}
	if it := items[0]; it.SourcePath != "c.pdf" || it.AcceptedPath != "Finance/2025_c.pdf" || it.DocType != "invoice" || it.Summary != "sum c.pdf" || it.AcceptedAt.IsZero() {
		t.Errorf("unexpected item: %+v", it)
	}

	page, total, _ := db.AcceptedItems(alice, "", 2, 2)
	if total != 3 || len(page) != 1 || page[0].ID != ids[0] {
		t.Errorf("second page: total %d, %+v", total, page)
	}
	if other, total, _ := db.AcceptedItems("bob", "", 10, 0); total != 1 || len(other) != 1 || other[0].AcceptedPath != "Bob/a.pdf" {
		t.Errorf("bob's list: %d %+v", total, other)
	}
}

func TestAcceptedItemsCanBeSearched(t *testing.T) {
	db := openTestDB(t)
	for _, it := range []struct{ src, dest, docType, date, summary string }{
		{"Scan_1.pdf", "Finance/Invoices/2026_Acme.pdf", "invoice", "2026-03-01", "Acme hosting March"},
		{"Scan_2.pdf", "Health/2026_Dr_Meier.pdf", "medical", "2026-02-11", "Check-up bill"},
		{"Scan_3.pdf", "Finance/Tax/100%_done.pdf", "tax", "", ""},
	} {
		id, _ := db.InsertPending(alice, PendingItem{SourcePath: it.src, DocType: it.docType, DocDate: it.date, Summary: it.summary, Confidence: 0.4})
		db.MarkAccepted(alice, id, it.dest, 0)
	}
	cases := map[string][]string{
		"finance":      {"Finance/Tax/100%_done.pdf", "Finance/Invoices/2026_Acme.pdf"}, // folder, any case
		"acme march":   {"Finance/Invoices/2026_Acme.pdf"},                              // every word, across fields
		"medical":      {"Health/2026_Dr_Meier.pdf"},                                    // type
		"2026-02":      {"Health/2026_Dr_Meier.pdf"},                                    // date
		"scan_2":       {"Health/2026_Dr_Meier.pdf"},                                    // original name; _ is literal
		"100%":         {"Finance/Tax/100%_done.pdf"},                                   // % is literal
		"acme medical": nil,
	}
	for q, want := range cases {
		items, total, err := db.AcceptedItems(alice, q, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, it := range items {
			got = append(got, it.AcceptedPath)
		}
		if total != len(want) || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: total %d, got %v, want %v", q, total, got, want)
		}
	}
	if items, _, _ := db.AcceptedItems(alice, "acme", 10, 0); items[0].Confidence != 0.4 || items[0].DocDate != "2026-03-01" {
		t.Errorf("item = %+v", items[0])
	}
}

func TestUndoAcceptedRestoresTheQueueAndForgetsTheDecision(t *testing.T) {
	db := openTestDB(t)
	id, _ := db.InsertPending(alice, PendingItem{SourcePath: "scan.pdf", DocType: "invoice", SuggestedDir: "Finance", ThumbnailPNG: []byte("png")})
	db.InsertCatalogEntry(alice, CatalogEntry{Path: "Finance/20250101_Bank.pdf", Dir: "Finance", Filename: "20250101_Bank.pdf", EmbeddingSource: "content"})
	db.InsertCatalogEntry(alice, CatalogEntry{Path: "Finance/other.pdf", Dir: "Finance", Filename: "other.pdf", EmbeddingSource: "content"})
	corrID, err := db.InsertCorrection(alice, "text", "invoice", "Finance", "guess.pdf", "Finance", "20250101_Bank.pdf", nil)
	if err != nil || corrID == 0 {
		t.Fatalf("correction id %d, %v", corrID, err)
	}
	otherCorr, _ := db.InsertCorrection(alice, "text", "letter", "", "", "Post", "x.pdf", nil)
	db.MarkAccepted(alice, id, "Finance/20250101_Bank.pdf", corrID)

	item, _ := db.PendingByID(alice, id)
	if item.Status != "accepted" || item.AcceptedPath != "Finance/20250101_Bank.pdf" || item.CorrectionID != corrID {
		t.Fatalf("accepted state not recorded: %+v", item)
	}

	ok, err := db.UndoAccepted(alice, id, item.AcceptedPath, item.CorrectionID)
	if err != nil || !ok {
		t.Fatalf("UndoAccepted = %v, %v", ok, err)
	}

	back, _ := db.PendingByID(alice, id)
	if back.Status != "pending" || back.AcceptedPath != "" || back.CorrectionID != 0 || back.SuggestedDir != "Finance" || back.DocType != "invoice" {
		t.Errorf("the item should be back in the queue with its suggestion: %+v", back)
	}
	if thumb, _ := db.PendingThumbnail(alice, id); string(thumb) != "png" {
		t.Error("the preview must survive")
	}
	if has, _ := db.CatalogHasPath(alice, "Finance/20250101_Bank.pdf"); has {
		t.Error("the catalog entry of the moved file must go")
	}
	if has, _ := db.CatalogHasPath(alice, "Finance/other.pdf"); !has {
		t.Error("other catalog entries must stay")
	}
	corrs, _ := db.AllCorrections(alice)
	if len(corrs) != 1 || corrs[0].FinalFilename != "x.pdf" {
		t.Errorf("only this decision's correction should go (kept id %d): %+v", otherCorr, corrs)
	}
	if _, total, _ := db.AcceptedItems(alice, "", 10, 0); total != 0 {
		t.Error("it must no longer be listed as accepted")
	}

	// Nothing left to undo.
	if ok, err := db.UndoAccepted(alice, id, item.AcceptedPath, item.CorrectionID); err != nil || ok {
		t.Errorf("a second undo = %v, %v; want false, nil", ok, err)
	}
}

func TestUndoAcceptedTouchesOnlyTheOwnersData(t *testing.T) {
	db := openTestDB(t)
	id, _ := db.InsertPending(alice, PendingItem{SourcePath: "scan.pdf"})
	db.InsertCatalogEntry(alice, CatalogEntry{Path: "a.pdf", Dir: ".", Filename: "a.pdf", EmbeddingSource: "path"})
	db.InsertCatalogEntry("bob", CatalogEntry{Path: "a.pdf", Dir: ".", Filename: "a.pdf", EmbeddingSource: "path"})
	corr, _ := db.InsertCorrection(alice, "t", "x", "", "", "A", "a.pdf", nil)
	db.MarkAccepted(alice, id, "a.pdf", corr)

	if ok, _ := db.UndoAccepted("bob", id, "a.pdf", corr); ok {
		t.Fatal("bob must not undo alice's item")
	}
	if item, _ := db.PendingByID(alice, id); item.Status != "accepted" {
		t.Error("alice's item must be unchanged")
	}
	if n, _ := db.CatalogCount("bob"); n != 1 {
		t.Error("bob's catalog entry must be unchanged")
	}
	if c, _ := db.AllCorrections(alice); len(c) != 1 {
		t.Error("alice's correction must be unchanged")
	}
}

// --- remapping stored paths when the folders change ---

// prefixing is what going from one folder to two does to the first one's paths.
func prefixing(prefix string) Remap {
	return func(p string) (string, bool) {
		if p == "" || p == "." {
			return prefix, true
		}
		return prefix + "/" + p, true
	}
}

func TestRemapCatalogKeepsEntriesAndEmbeddings(t *testing.T) {
	db := openTestDB(t)
	db.InsertCatalogEntry(alice, CatalogEntry{Path: "Finance/a.pdf", Dir: "Finance", Filename: "a.pdf", Embedding: []byte{1, 2}, EmbeddingSource: "content", ContentText: "text a"})
	db.InsertCatalogEntry(alice, CatalogEntry{Path: "top.pdf", Dir: ".", Filename: "top.pdf", Embedding: []byte{3}, EmbeddingSource: "path"})
	// A folder called like the new prefix must not trip up the renaming.
	db.InsertCatalogEntry(alice, CatalogEntry{Path: "Family/Finance/a.pdf", Dir: "Family/Finance", Filename: "a.pdf", Embedding: []byte{4}, EmbeddingSource: "path"})
	db.InsertCatalogEntry("bob", CatalogEntry{Path: "Finance/a.pdf", Dir: "Finance", Filename: "a.pdf", EmbeddingSource: "path"})

	if err := db.RemapCatalog(alice, prefixing("Family")); err != nil {
		t.Fatal(err)
	}
	got := map[string]CatalogEntry{}
	all, _ := db.AllCatalogEntries(alice)
	for _, e := range all {
		got[e.Path] = e
	}
	if len(got) != 3 {
		t.Fatalf("entries = %+v", all)
	}
	if e := got["Family/Finance/a.pdf"]; e.Dir == "" {
		t.Fatal("missing")
	}
	// The one that was at Finance/a.pdf kept its embedding and text under the new path...
	var moved CatalogEntry
	for _, e := range all {
		if e.ContentText == "text a" {
			moved = e
		}
	}
	if moved.Path != "Family/Finance/a.pdf" || moved.Dir != "Family/Finance" || moved.Filename != "a.pdf" || moved.EmbeddingSource != "content" || len(moved.Embedding) != 2 {
		t.Errorf("moved entry = %+v", moved)
	}
	// ...next to the one that already lived in a folder called Family.
	if e := got["Family/Family/Finance/a.pdf"]; e.Dir != "Family/Family/Finance" || e.EmbeddingSource != "path" {
		t.Errorf("the pre-existing Family folder = %+v", e)
	}
	if e := got["Family/top.pdf"]; e.Dir != "Family" {
		t.Errorf("a file at the top: %+v", e)
	}
	if other, _ := db.AllCatalogEntries("bob"); len(other) != 1 || other[0].Path != "Finance/a.pdf" {
		t.Errorf("bob's catalog must not be touched: %+v", other)
	}
}

func TestRemapCatalogDropsEntriesOfRemovedFolders(t *testing.T) {
	db := openTestDB(t)
	db.InsertCatalogEntry(alice, CatalogEntry{Path: "Family/a.pdf", Dir: "Family", Filename: "a.pdf", EmbeddingSource: "path"})
	db.InsertCatalogEntry(alice, CatalogEntry{Path: "Gone/b.pdf", Dir: "Gone", Filename: "b.pdf", EmbeddingSource: "path"})
	strip := func(p string) (string, bool) {
		if strings.HasPrefix(p, "Family/") {
			return strings.TrimPrefix(p, "Family/"), true
		}
		return "", false
	}
	if err := db.RemapCatalog(alice, strip); err != nil {
		t.Fatal(err)
	}
	all, _ := db.AllCatalogEntries(alice)
	if len(all) != 1 || all[0].Path != "a.pdf" || all[0].Dir != "." {
		t.Errorf("catalog = %+v", all)
	}
}

func TestRemapPendingFollowsFoldersAndKeepsHistory(t *testing.T) {
	db := openTestDB(t)
	waiting, _ := db.InsertPending(alice, PendingItem{SourcePath: "scan.pdf", SuggestedDir: "Finance"})
	rejected, _ := db.InsertPending(alice, PendingItem{SourcePath: "no.pdf"})
	db.ResolvePending(alice, rejected, "rejected")
	accepted, _ := db.InsertPending(alice, PendingItem{SourcePath: "done.pdf"})
	db.MarkAccepted(alice, accepted, "Finance/x.pdf", 0)
	bobItem, _ := db.InsertPending("bob", PendingItem{SourcePath: "scan.pdf", SuggestedDir: "Finance"})

	if err := db.RemapPending(alice, prefixing("Scans"), prefixing("Family")); err != nil {
		t.Fatal(err)
	}
	if it, _ := db.PendingByID(alice, waiting); it.SourcePath != "Scans/scan.pdf" || it.SuggestedDir != "Family/Finance" || it.Status != "pending" {
		t.Errorf("waiting = %+v", it)
	}
	if it, _ := db.PendingByID(alice, rejected); it.SourcePath != "Scans/no.pdf" || it.Status != "rejected" {
		t.Errorf("rejected = %+v", it)
	}
	if it, _ := db.PendingByID(alice, accepted); it.SourcePath != "Scans/done.pdf" || it.AcceptedPath != "Family/Finance/x.pdf" {
		t.Errorf("accepted (undo needs both paths) = %+v", it)
	}
	if st, _ := db.PendingStatus(alice, "Scans/scan.pdf"); st != "pending" {
		t.Errorf("status lookup by the new path = %q", st)
	}
	if it, _ := db.PendingByID("bob", bobItem); it.SourcePath != "scan.pdf" || it.SuggestedDir != "Finance" {
		t.Errorf("bob's item must be untouched: %+v", it)
	}
}

func TestRemapPendingDropsItemsOfRemovedUploadFoldersAndClearsStaleDestinations(t *testing.T) {
	db := openTestDB(t)
	keep, _ := db.InsertPending(alice, PendingItem{SourcePath: "Desk/a.pdf", SuggestedDir: "Gone/Finance"})
	gone, _ := db.InsertPending(alice, PendingItem{SourcePath: "Old/b.pdf"})
	acc, _ := db.InsertPending(alice, PendingItem{SourcePath: "Desk/c.pdf"})
	db.MarkAccepted(alice, acc, "Gone/y.pdf", 0)

	onlyDesk := func(p string) (string, bool) {
		if strings.HasPrefix(p, "Desk/") {
			return p, true
		}
		return "", false
	}
	noArchive := func(p string) (string, bool) { return "", false }
	if err := db.RemapPending(alice, onlyDesk, noArchive); err != nil {
		t.Fatal(err)
	}
	if _, err := db.PendingByID(alice, gone); err == nil {
		t.Error("an item whose upload folder is gone must be dropped")
	}
	it, err := db.PendingByID(alice, keep)
	if err != nil || it.SuggestedDir != "" {
		t.Errorf("a suggestion into a removed archive is cleared: %+v, %v", it, err)
	}
	if it, _ := db.PendingByID(alice, acc); it.AcceptedPath != "" {
		t.Errorf("a destination in a removed archive can no longer be undone: %+v", it)
	}
	if _, total, _ := db.AcceptedItems(alice, "", 10, 0); total != 0 {
		t.Error("it must not be listed for undo")
	}
}

func TestRemapPendingSurvivesPathsThatSwapPlaces(t *testing.T) {
	db := openTestDB(t)
	a, _ := db.InsertPending(alice, PendingItem{SourcePath: "x.pdf"})
	b, _ := db.InsertPending(alice, PendingItem{SourcePath: "A/x.pdf"})
	// "x.pdf" -> "A/x.pdf" while "A/x.pdf" -> "A/A/x.pdf": no clash on the way.
	if err := db.RemapPending(alice, prefixing("A"), func(p string) (string, bool) { return p, true }); err != nil {
		t.Fatal(err)
	}
	if it, _ := db.PendingByID(alice, a); it.SourcePath != "A/x.pdf" {
		t.Errorf("a = %q", it.SourcePath)
	}
	if it, _ := db.PendingByID(alice, b); it.SourcePath != "A/A/x.pdf" {
		t.Errorf("b = %q", it.SourcePath)
	}
}

func TestRemapCorrectionsKeepsExamplesInTheNewNames(t *testing.T) {
	db := openTestDB(t)
	db.InsertCorrection(alice, "t", "x", "", "", "Finance", "a.pdf", []byte{1})
	db.InsertCorrection(alice, "t", "x", "", "", ".", "root.pdf", []byte{2})
	db.InsertCorrection(alice, "t", "x", "", "", "Gone/Dir", "b.pdf", []byte{3})
	db.InsertCorrection("bob", "t", "x", "", "", "Finance", "a.pdf", nil)

	remap := func(p string) (string, bool) {
		if strings.HasPrefix(p, "Gone") {
			return "", false
		}
		return prefixing("Family")(p)
	}
	if err := db.RemapCorrections(alice, remap); err != nil {
		t.Fatal(err)
	}
	got, _ := db.AllCorrections(alice)
	dirs := map[string]string{}
	for _, c := range got {
		dirs[c.FinalFilename] = c.FinalDir
	}
	if len(got) != 2 || dirs["a.pdf"] != "Family/Finance" || dirs["root.pdf"] != "Family" {
		t.Errorf("corrections = %+v", got)
	}
	if other, _ := db.AllCorrections("bob"); len(other) != 1 || other[0].FinalDir != "Finance" {
		t.Errorf("bob's corrections must be untouched: %+v", other)
	}
}

func TestRemapCorrectionsRenamesTheSuggestedFolderToo(t *testing.T) {
	db := openTestDB(t)
	db.InsertCorrection(alice, "t", "x", "Finance", "a.pdf", "Finance", "a.pdf", []byte{1})
	db.InsertCorrection(alice, "t", "x", ".", "r.pdf", ".", "r.pdf", []byte{2})
	db.InsertCorrection(alice, "t", "x", "Gone/Dir", "b.pdf", "Finance", "b.pdf", []byte{3})
	before, _ := db.SuggestionQualityOf(alice, 0)

	remap := func(p string) (string, bool) {
		if strings.HasPrefix(p, "Gone") {
			return "", false
		}
		return prefixing("Family")(p)
	}
	if err := db.RemapCorrections(alice, remap); err != nil {
		t.Fatal(err)
	}
	after, _ := db.SuggestionQualityOf(alice, 0)
	if before.FolderKept != 2 || after.FolderKept != 2 || after.Decisions != 3 {
		t.Errorf("kept folders must survive the remap: before %+v, after %+v", before.QualityCounts, after.QualityCounts)
	}
}

func TestCatalogSizeCountsTheUsersEntriesInBytes(t *testing.T) {
	db := openTestDB(t)
	if n, err := db.CatalogSize(alice); err != nil || n != 0 {
		t.Fatalf("empty catalog: got (%d, %v), want 0", n, err)
	}
	// "ä" is two bytes in UTF-8; the embedding is 8 bytes.
	if err := db.InsertCatalogEntry(alice, CatalogEntry{
		Path: "F/ä.pdf", Dir: "F", Filename: "ä.pdf", ContentText: "hi",
		Embedding: []byte{1, 2, 3, 4, 5, 6, 7, 8}, EmbeddingSource: "content",
	}); err != nil {
		t.Fatal(err)
	}
	const bob = "bob"
	db.InsertCatalogEntry(bob, CatalogEntry{Path: "x.pdf", Dir: ".", Filename: "x.pdf", ContentText: "lots of text", EmbeddingSource: "content"})

	want := int64(len("F/ä.pdf") + len("F") + len("ä.pdf") + len("hi") + 8 + len("content"))
	if n, err := db.CatalogSize(alice); err != nil || n != want {
		t.Errorf("alice: got (%d, %v), want %d", n, err, want)
	}
	if err := db.ClearCatalog(alice); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.CatalogSize(alice); n != 0 {
		t.Errorf("after clear: %d, want 0", n)
	}
	if n, _ := db.CatalogSize(bob); n == 0 {
		t.Error("bob's index was purged with alice's")
	}
}

func TestIndexStopIsRememberedPerUserUntilCleared(t *testing.T) {
	db := openTestDB(t)
	if st, err := db.IndexStopped(alice); err != nil || st.Stopped {
		t.Fatalf("new user: got (%+v, %v)", st, err)
	}
	if err := db.SetIndexStopped(alice, true); err != nil {
		t.Fatal(err)
	}
	st, err := db.IndexStopped(alice)
	if err != nil || !st.Stopped || !st.Full || time.Since(st.At) > time.Minute {
		t.Errorf("after stop: got (%+v, %v)", st, err)
	}
	if st, _ := db.IndexStopped("bob"); st.Stopped {
		t.Error("bob's indexing is not stopped")
	}
	db.SetIndexStopped(alice, false) // stopping again replaces the mode
	if st, _ := db.IndexStopped(alice); !st.Stopped || st.Full {
		t.Errorf("after second stop: %+v", st)
	}
	if err := db.ClearIndexStopped(alice); err != nil {
		t.Fatal(err)
	}
	if st, _ := db.IndexStopped(alice); st.Stopped {
		t.Error("still stopped after clearing")
	}
}

func TestIndexPauseIsRememberedAndReplacedByAStop(t *testing.T) {
	db := openTestDB(t)
	if err := db.SetIndexPaused(alice, true); err != nil {
		t.Fatal(err)
	}
	if st, err := db.IndexStopped(alice); err != nil || !st.Paused || st.Stopped || !st.Full {
		t.Errorf("after pause: got (%+v, %v)", st, err)
	}
	db.SetIndexStopped(alice, false) // stopping a paused run
	if st, _ := db.IndexStopped(alice); !st.Stopped || st.Paused || st.Full {
		t.Errorf("after stop: %+v", st)
	}
	db.SetIndexPaused(alice, false)
	db.ClearIndexStopped(alice)
	if st, _ := db.IndexStopped(alice); st.Paused || st.Stopped {
		t.Errorf("after clearing: %+v", st)
	}
}

func TestPendingCountsEmpty(t *testing.T) {
	db := openTestDB(t)
	counts, err := db.PendingCounts("nobody")
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 0 {
		t.Fatalf("want no counts, got %v", counts)
	}
}

func TestTextLayerSetting(t *testing.T) {
	db := openTestDB(t)
	if on, err := db.TextLayer(alice); err != nil || on {
		t.Fatalf("off by default: %v, %v", on, err)
	}
	if err := db.SetTextLayer(alice, true); err != nil {
		t.Fatal(err)
	}
	// Before any folders are saved, and kept when they are.
	if s, _ := db.GetUserSettings(alice); s.Configured() {
		t.Errorf("turning on the text layer must not make up folders: %+v", s)
	}
	if err := db.SaveUserSettings(alice, UserSettings{Uploads: []Folder{{Kind: "local", Path: "/in"}}, Archives: []Folder{{Kind: "local", Path: "/out"}}}); err != nil {
		t.Fatal(err)
	}
	if on, _ := db.TextLayer(alice); !on {
		t.Error("saving folders must keep the text layer setting")
	}
	if on, _ := db.TextLayer("bob"); on {
		t.Error("the setting is per user")
	}
	if err := db.SetTextLayer(alice, false); err != nil {
		t.Fatal(err)
	}
	if on, _ := db.TextLayer(alice); on {
		t.Error("turned off")
	}
}

func TestOpenForgetsCatalogEntriesThatArentPDFs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"Finance/invoice.pdf", "Letters/LETTER.PDF", "Media/holiday.mp4", "Finance/budget.xlsx"} {
		if err := db.InsertCatalogEntry(alice, CatalogEntry{
			Path: p, Dir: filepath.Dir(p), Filename: filepath.Base(p),
			Embedding: []byte{1, 2, 3, 4}, EmbeddingSource: "path",
		}); err != nil {
			t.Fatalf("insert %s: %v", p, err)
		}
	}
	db.Close()

	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sources, err := db.CatalogSources(alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 2 || sources["Finance/invoice.pdf"] == "" || sources["Letters/LETTER.PDF"] == "" {
		t.Fatalf("expected only the PDFs to remain, got %v", sources)
	}
}
