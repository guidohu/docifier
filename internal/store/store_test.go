package store

import (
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
}
