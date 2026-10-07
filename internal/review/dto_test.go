package review

import (
	"testing"

	"docifier/internal/store"
)

func TestToPendingDTOExposesCandidatesAndNeighbors(t *testing.T) {
	dto := toPendingDTO(store.PendingItem{
		ID:             1,
		CandidatesJSON: `[{"dir":"_Family","score":0.9,"count":2,"exampleFilenames":["a.pdf","b.pdf"]}]`,
		NeighborsJSON:  `[{"path":"_Family/a.pdf","score":0.95}]`,
	})
	if len(dto.Candidates) != 1 || dto.Candidates[0].Dir != "_Family" || len(dto.Candidates[0].ExampleFilenames) != 2 {
		t.Errorf("unexpected candidates: %+v", dto.Candidates)
	}
	if len(dto.Neighbors) != 1 || dto.Neighbors[0].Path != "_Family/a.pdf" || dto.Neighbors[0].Score != 0.95 {
		t.Errorf("unexpected neighbors: %+v", dto.Neighbors)
	}
}
