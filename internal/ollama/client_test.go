package ollama

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGenerateReturnsText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"response":"hello world","done":true,"done_reason":"stop","eval_count":3}`))
	}))
	defer srv.Close()

	c := New(srv.URL)
	got, err := c.Generate(context.Background(), "some-model", "prompt", nil, false, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "hello world" {
		t.Errorf("got %q", got)
	}
}

// TestGenerateReportsStreamedProgress guards the feature behind showing
// "busy and making progress" in the review queue: a long generation is
// requested with stream:true, and onProgress must be called as each chunk
// arrives (not just once at the end), with an increasing token count.
func TestGenerateReportsStreamedProgress(t *testing.T) {
	var sawStream bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req generateRequest
		json.NewDecoder(r.Body).Decode(&req)
		sawStream = req.Stream

		chunks := []string{
			`{"response":"hel","done":false}`,
			`{"response":"lo ","done":false}`,
			`{"response":"world","done":true,"done_reason":"stop","eval_count":3}`,
		}
		for _, c := range chunks {
			w.Write([]byte(c + "\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
	}))
	defer srv.Close()

	c := New(srv.URL)
	var progress []int
	got, err := c.Generate(context.Background(), "some-model", "prompt", nil, false, func(tokens int) {
		progress = append(progress, tokens)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "hello world" {
		t.Errorf("got %q", got)
	}
	if !sawStream {
		t.Error("expected the request to ask Ollama for a streamed response")
	}
	if len(progress) != 3 {
		t.Fatalf("expected onProgress called once per chunk, got %v", progress)
	}
	for i, v := range progress {
		if v != i+1 {
			t.Errorf("expected increasing token counts, got %v", progress)
			break
		}
	}
}

// TestGenerateEmptyResponseIsADiagnosableError guards against a real
// production failure: Ollama can return HTTP 200 with an empty "response"
// field (eval_count 0) when a model generates no tokens at all — seen with
// a vision model + image input. Previously this silently returned "", nil
// and the caller's JSON parse failed with an opaque "unexpected end of
// JSON input", losing the done_reason/eval_count that actually explain why.
func TestGenerateEmptyResponseIsADiagnosableError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"response":"","done":true,"done_reason":"load","eval_count":0}`))
	}))
	defer srv.Close()

	c := New(srv.URL)
	_, err := c.Generate(context.Background(), "qwen3-vl:4b", "prompt", [][]byte{{1, 2, 3}}, true, nil)
	if err == nil {
		t.Fatal("expected an error for an empty model response, got nil")
	}
	for _, want := range []string{"qwen3-vl:4b", "load", "eval_count=0"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("expected error to mention %q for diagnosability, got: %v", want, err)
		}
	}
}

// TestGenerateEmptyResponseOnLengthCutoffIsADiagnosableError guards against
// what actually happened in production: eval_count was 1075 (real work
// happened) and done_reason was "length" (cut off by the token/context
// budget, not a natural stop) — yet Ollama's "response" field still came
// back empty. The error must say a length cutoff happened, not claim zero
// tokens were generated (that was the bug: the message was hardcoded to
// the eval_count=0 explanation regardless of what actually occurred).
func TestGenerateEmptyResponseOnLengthCutoffIsADiagnosableError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"response":"","done":true,"done_reason":"length","eval_count":1075}`))
	}))
	defer srv.Close()

	c := New(srv.URL)
	_, err := c.Generate(context.Background(), "qwen3-vl:4b", "prompt", [][]byte{{1, 2, 3}}, false, nil)
	if err == nil {
		t.Fatal("expected an error for an empty response on a length cutoff")
	}
	for _, want := range []string{"length", "eval_count=1075", "cut off", "num_predict", "num_ctx"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("expected error to mention %q, got: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "generated no tokens") {
		t.Errorf("error wrongly claims zero tokens were generated when eval_count was 1075: %v", err)
	}
}

// TestGenerateSetsGenerousTokenBudget guards against the root cause of the
// length-cutoff bug above: without explicit num_predict/num_ctx, Ollama's
// own defaults are tuned for short chat replies and are nowhere near
// enough for a page image plus a full document transcription in JSON.
func TestGenerateSetsGenerousTokenBudget(t *testing.T) {
	var captured generateRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&captured)
		w.Write([]byte(`{"response":"ok","done":true}`))
	}))
	defer srv.Close()

	c := New(srv.URL)
	if _, err := c.Generate(context.Background(), "model", "prompt", nil, false, nil); err != nil {
		t.Fatal(err)
	}
	if captured.Options.NumPredict < 2048 {
		t.Errorf("num_predict=%d is too small for a JSON document transcription", captured.Options.NumPredict)
	}
	if captured.Options.NumCtx < 8192 {
		t.Errorf("num_ctx=%d is too small for prompt + page images + output", captured.Options.NumCtx)
	}
}

func TestGenerateHTTPErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("model not found"))
	}))
	defer srv.Close()

	c := New(srv.URL)
	_, err := c.Generate(context.Background(), "missing-model", "prompt", nil, false, nil)
	if err == nil || !strings.Contains(err.Error(), "model not found") {
		t.Fatalf("expected error to surface the server's error body, got: %v", err)
	}
}

func TestEmbedReturnsVector(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"embedding":[0.1,0.2,0.3]}`))
	}))
	defer srv.Close()

	c := New(srv.URL)
	got, err := c.Embed(context.Background(), "embed-model", "some text")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 3 || got[0] != 0.1 {
		t.Errorf("got %v", got)
	}
}

func TestTagsListsModelNames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"models":[{"name":"qwen3-vl:4b"},{"name":"embeddinggemma:latest"}]}`))
	}))
	defer srv.Close()

	c := New(srv.URL)
	got, err := c.Tags(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"qwen3-vl:4b", "embeddinggemma:latest"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %v, want %v", got, want)
	}
}
