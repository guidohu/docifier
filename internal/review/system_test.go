package review

import (
	"reflect"
	"testing"
)

func TestMissingModels(t *testing.T) {
	pulled := []string{"qwen2.5:1.5b", "embeddinggemma:latest"}
	if got := missingModels(pulled, "qwen2.5:1.5b", "embeddinggemma"); len(got) != 0 {
		t.Fatalf("want none missing, got %v", got)
	}
	if got := missingModels(pulled, "qwen2.5:7b", "embeddinggemma:latest"); !reflect.DeepEqual(got, []string{"qwen2.5:7b"}) {
		t.Fatalf("got %v", got)
	}
	if got := missingModels([]string{"nomic-embed-text"}, "nomic-embed-text:latest"); len(got) != 0 {
		t.Fatalf("untagged pulled name should match :latest, got %v", got)
	}
}
