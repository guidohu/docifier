package vec

import (
	"math"
	"testing"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	in := []float32{0.1, -0.2, 3.5, 0, 1e-7}
	out := Decode(Encode(in))
	if len(out) != len(in) {
		t.Fatalf("length mismatch: got %d want %d", len(out), len(in))
	}
	for i := range in {
		if out[i] != in[i] {
			t.Errorf("index %d: got %v want %v", i, out[i], in[i])
		}
	}
}

func TestCosineIdentical(t *testing.T) {
	v := []float32{1, 2, 3}
	if got := Cosine(v, v); math.Abs(got-1) > 1e-6 {
		t.Errorf("cosine of identical vectors = %v, want 1", got)
	}
}

func TestCosineOrthogonal(t *testing.T) {
	a := []float32{1, 0}
	b := []float32{0, 1}
	if got := Cosine(a, b); math.Abs(got) > 1e-6 {
		t.Errorf("cosine of orthogonal vectors = %v, want 0", got)
	}
}

func TestCosineOpposite(t *testing.T) {
	a := []float32{1, 1}
	b := []float32{-1, -1}
	if got := Cosine(a, b); math.Abs(got+1) > 1e-6 {
		t.Errorf("cosine of opposite vectors = %v, want -1", got)
	}
}

func TestCosineMismatchedLengthOrEmpty(t *testing.T) {
	if got := Cosine([]float32{1, 2}, []float32{1}); got != 0 {
		t.Errorf("mismatched length should give 0, got %v", got)
	}
	if got := Cosine(nil, nil); got != 0 {
		t.Errorf("empty vectors should give 0, got %v", got)
	}
}

func TestCosineRanksMoreSimilarHigher(t *testing.T) {
	query := []float32{1, 1, 0}
	close := []float32{1, 0.9, 0.1}
	far := []float32{-1, -1, 0}
	if Cosine(query, close) <= Cosine(query, far) {
		t.Errorf("expected close vector to score higher than far vector")
	}
}
