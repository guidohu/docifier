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
		w.Write([]byte(`{"message":{"content":"hello world"},"done":true,"done_reason":"stop","eval_count":3}`))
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

// TestGenerateUsesChatEndpoint guards against regressing to /api/generate:
// on reasoning-capable models (the qwen3 family), that endpoint has a known
// Ollama bug where disabling "think" together with JSON format produces a
// completely empty response (eval_count=0) — see TestGenerateEmptyResponse
// IsADiagnosableError's doc comment. /api/chat doesn't hit it.
func TestGenerateUsesChatEndpoint(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Write([]byte(`{"message":{"content":"ok"},"done":true,"done_reason":"stop","eval_count":1}`))
	}))
	defer srv.Close()

	c := New(srv.URL)
	if _, err := c.Generate(context.Background(), "model", "prompt", nil, false, nil); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/chat" {
		t.Errorf("expected Generate to call /api/chat, got %q", gotPath)
	}
}

// TestGenerateReportsStreamedProgress guards the feature behind showing
// "busy and making progress" in the review queue: a long generation is
// requested with stream:true, and onProgress must be called as each chunk
// arrives (not just once at the end), with an increasing token count.
func TestGenerateReportsStreamedProgress(t *testing.T) {
	var sawStream bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		json.NewDecoder(r.Body).Decode(&req)
		sawStream = req.Stream

		chunks := []string{
			`{"message":{"content":"hel"},"done":false}`,
			`{"message":{"content":"lo "},"done":false}`,
			`{"message":{"content":"world"},"done":true,"done_reason":"stop","eval_count":3}`,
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
	var texts []string
	got, err := c.Generate(context.Background(), "some-model", "prompt", nil, false, func(tokens int, textSoFar string) {
		progress = append(progress, tokens)
		texts = append(texts, textSoFar)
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
	if texts[0] != "hel" || texts[1] != "hello " || texts[2] != "hello world" {
		t.Errorf("expected the accumulated text so far on each call, got %v", texts)
	}
}

// TestGenerateEmptyResponseIsADiagnosableError guards against a real
// production failure: Ollama can return HTTP 200 with an empty response
// (eval_count 0) when a model generates no tokens at all — seen with a
// vision model + image input. Previously this silently returned "", nil
// and the caller's JSON parse failed with an opaque "unexpected end of
// JSON input", losing the done_reason/eval_count that actually explain why.
func TestGenerateEmptyResponseIsADiagnosableError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"message":{"content":""},"done":true,"done_reason":"load","eval_count":0}`))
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
// budget, not a natural stop) — yet Ollama's response still came back
// empty. The error must say a length cutoff happened, not claim zero
// tokens were generated (that was the bug: the message was hardcoded to
// the eval_count=0 explanation regardless of what actually occurred).
func TestGenerateEmptyResponseOnLengthCutoffIsADiagnosableError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"message":{"content":""},"done":true,"done_reason":"length","eval_count":1075}`))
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

// TestGenerateSetsExplicitTokenBudget guards against relying on Ollama's
// own defaults (tuned for short chat replies, fine here) while also
// guarding against the opposite mistake: an overly large num_ctx allocates
// a proportionally large KV cache up front, which alone can get the whole
// process OOM-killed on a memory-constrained host before generation even
// starts (seen in production at num_ctx=16384). The only caller left sends
// a short prompt and expects a short JSON object back, so the budget
// should stay small.
func TestGenerateSetsExplicitTokenBudget(t *testing.T) {
	var captured chatRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&captured)
		w.Write([]byte(`{"message":{"content":"ok"},"done":true}`))
	}))
	defer srv.Close()

	c := New(srv.URL)
	if _, err := c.Generate(context.Background(), "model", "prompt", nil, false, nil); err != nil {
		t.Fatal(err)
	}
	if captured.Options.NumPredict < 128 {
		t.Errorf("num_predict=%d is too small for a short JSON object", captured.Options.NumPredict)
	}
	if captured.Options.NumCtx < 512 || captured.Options.NumCtx > 4096 {
		t.Errorf("num_ctx=%d should be modest: enough for a short prompt, not so large it risks an OOM kill", captured.Options.NumCtx)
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

func TestEmbedCropsLongText(t *testing.T) {
	var got int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req embedRequest
		json.NewDecoder(r.Body).Decode(&req)
		got = len([]rune(req.Prompt))
		w.Write([]byte(`{"embedding":[1]}`))
	}))
	defer srv.Close()

	// Multi-byte runes: cropping must count characters, not bytes.
	if _, err := New(srv.URL).Embed(context.Background(), "m", strings.Repeat("ä", maxEmbedChars*3)); err != nil {
		t.Fatal(err)
	}
	if got != maxEmbedChars {
		t.Errorf("sent %d chars, want %d", got, maxEmbedChars)
	}
}

func TestEmbedShrinksAndRetriesWhenOllamaSaysTooLong(t *testing.T) {
	var sizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req embedRequest
		json.NewDecoder(r.Body).Decode(&req)
		n := len([]rune(req.Prompt))
		sizes = append(sizes, n)
		if n > 1500 {
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"error":"the input length exceeds the context length"}`))
			return
		}
		w.Write([]byte(`{"embedding":[1,2]}`))
	}))
	defer srv.Close()

	emb, err := New(srv.URL).Embed(context.Background(), "m", strings.Repeat("x", 20000))
	if err != nil {
		t.Fatalf("expected success after shrinking, got %v (sizes %v)", err, sizes)
	}
	if len(emb) != 2 {
		t.Errorf("got %v", emb)
	}
	want := []int{6000, 3000, 1500}
	if len(sizes) != len(want) || sizes[0] != want[0] || sizes[1] != want[1] || sizes[2] != want[2] {
		t.Errorf("attempt sizes = %v, want %v", sizes, want)
	}
}

func TestEmbedGivesUpOnContextErrorAtMinimumSize(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error":"the input length exceeds the context length"}`))
	}))
	defer srv.Close()

	_, err := New(srv.URL).Embed(context.Background(), "m", strings.Repeat("x", 20000))
	if err == nil || !strings.Contains(err.Error(), "exceeds the context length") {
		t.Fatalf("expected the server's error, got %v", err)
	}
	if calls > 10 {
		t.Errorf("retry loop did not terminate promptly: %d calls", calls)
	}
}

func TestEmbedDoesNotRetryOtherErrors(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"error":"model not found"}`))
	}))
	defer srv.Close()

	if _, err := New(srv.URL).Embed(context.Background(), "m", "text"); err == nil {
		t.Fatal("expected error")
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1", calls)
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

// Chat keeps the whole exchange — settings, raw response and counts — for
// the review UI's technical details.
func TestChatReturnsTheExchange(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"message":{"content":"{\"a\":1}"},"done":true,"done_reason":"stop","eval_count":5,"prompt_eval_count":42}`))
	}))
	defer srv.Close()

	ex, err := New(srv.URL).Chat(context.Background(), "m", "the prompt", [][]byte{{1}}, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ex.Model != "m" || ex.Prompt != "the prompt" || ex.Images != 1 || ex.Response != `{"a":1}` {
		t.Errorf("exchange = %+v", ex)
	}
	if ex.DoneReason != "stop" || ex.PromptTokens != 42 || ex.ResponseTokens != 5 {
		t.Errorf("counts = %q, %d, %d", ex.DoneReason, ex.PromptTokens, ex.ResponseTokens)
	}
	if ex.Options["format"] != "json" || ex.Options["num_ctx"] == nil || ex.Options["temperature"] == nil {
		t.Errorf("options = %v", ex.Options)
	}
}

func TestChatKeepsTheExchangeOfAFailedCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"message":{"content":""},"done":true,"done_reason":"length","eval_count":7}`))
	}))
	defer srv.Close()

	ex, err := New(srv.URL).Chat(context.Background(), "m", "p", nil, false, nil)
	if err == nil || ex.Prompt != "p" || ex.DoneReason != "length" || ex.ResponseTokens != 7 {
		t.Errorf("got (%+v, %v)", ex, err)
	}
}
