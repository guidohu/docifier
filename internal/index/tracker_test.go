package index

import (
	"testing"
	"time"

	"docifier/internal/ocr"
	"docifier/internal/ollama"
	"docifier/internal/store"
)

func openTestDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestStartGuardsAgainstConcurrentRuns(t *testing.T) {
	tr := &Tracker{}
	tr.mu.Lock()
	tr.status.Running = true
	tr.mu.Unlock()

	if started := tr.Start(nil, alice, nil, nil, "", 0, 0, nil); started {
		t.Fatal("expected Start to refuse a second concurrent run")
	}
}

func TestStartOnEmptyArchiveFinishesCleanly(t *testing.T) {
	db := openTestDB(t)
	// No archive files means Sync never needs to call Ollama or OCR, so
	// unreachable clients are fine here.
	client := ollama.New("http://127.0.0.1:1")
	ocrClient := ocr.New("http://127.0.0.1:1")
	archiveRoot := t.TempDir()

	tr := &Tracker{}
	if started := tr.Start(db, alice, client, ocrClient, "embed-model", 3, 150, localFS(t, archiveRoot)); !started {
		t.Fatal("expected Start to begin a run")
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !tr.Snapshot().Running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	st := tr.Snapshot()
	if st.Running {
		t.Fatal("expected run to finish within 5s")
	}
	if !st.HasRunOnce {
		t.Error("expected HasRunOnce to be true after a completed run")
	}
	if st.LastErr != "" {
		t.Errorf("expected no error for an empty archive, got %q", st.LastErr)
	}
	if st.LastAdded != 0 {
		t.Errorf("expected 0 added for an empty archive, got %d", st.LastAdded)
	}
}
