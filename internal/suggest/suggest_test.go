package suggest

import (
	"testing"

	"docifier/internal/store"
	"docifier/internal/vec"
)

func entry(path string, embedding []float32) store.CatalogEntry {
	return store.CatalogEntry{Path: path, Dir: "d", Filename: path, Embedding: vec.Encode(embedding)}
}

func TestNeighborsRanksBySimilarityAndRespectsK(t *testing.T) {
	entries := []store.CatalogEntry{
		entry("close.pdf", []float32{1, 1, 0}),
		entry("far.pdf", []float32{-1, -1, 0}),
		entry("medium.pdf", []float32{1, 0, 0}),
	}
	query := []float32{1, 0.9, 0}

	got := Neighbors(entries, query, 2)
	if len(got) != 2 {
		t.Fatalf("expected 2 neighbors, got %d", len(got))
	}
	if got[0].Path != "close.pdf" {
		t.Errorf("expected closest match first, got %q", got[0].Path)
	}
	if got[1].Path != "medium.pdf" {
		t.Errorf("expected second-closest match second, got %q", got[1].Path)
	}
}

func TestNeighborsSkipsEntriesWithoutEmbeddings(t *testing.T) {
	entries := []store.CatalogEntry{
		{Path: "no-embedding.pdf"},
		entry("has-embedding.pdf", []float32{1, 0}),
	}
	got := Neighbors(entries, []float32{1, 0}, 5)
	if len(got) != 1 || got[0].Path != "has-embedding.pdf" {
		t.Fatalf("expected only the entry with an embedding, got %+v", got)
	}
}

func TestNeighborsKLargerThanAvailable(t *testing.T) {
	entries := []store.CatalogEntry{entry("only.pdf", []float32{1, 0})}
	got := Neighbors(entries, []float32{1, 0}, 10)
	if len(got) != 1 {
		t.Fatalf("expected 1 neighbor, got %d", len(got))
	}
}
