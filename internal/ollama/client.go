// Package ollama is a minimal client for the local Ollama HTTP API:
// vision/text generation and embeddings, nothing else.
package ollama

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// A generous ceiling: on CPU-only hardware a vision model can run well
// under 15 tokens/sec, and with NumPredict allowing up to DefaultNumPredict
// output tokens plus non-trivial image-prefill time, generation alone can
// take several minutes. http.Client's Timeout covers the whole round trip
// (including streaming the body to completion), not just connecting, so
// this is what bounds a single Generate call overall.
const requestTimeout = 30 * time.Minute

func New(baseURL string) *Client {
	return &Client{
		BaseURL: baseURL,
		HTTP:    &http.Client{Timeout: requestTimeout},
	}
}

// The callers (suggest.Analyze's date/summary extraction and
// suggest.Suggest's filename generation) send a modest text prompt — up to
// a couple thousand characters of OCR text, or a summary plus a handful of
// archive paths — and expect a short JSON object back, nowhere near what
// the old classification call needed (a full-page document transcription
// plus page images). Keep the budget small: a
// large num_ctx allocates a proportionally large KV cache up front
// (observed: ~2.3GiB at num_ctx=16384 for a 4B model), which is enough on
// its own to get the whole process OOM-killed on a memory-constrained
// host well before generation even starts.
const (
	// DefaultNumPredict is exported so callers streaming a Generate call can
	// turn the token count their onProgress callback receives into a rough
	// completion fraction (tokens / DefaultNumPredict) for a progress bar —
	// an approximation of generation effort, not a measurement of how much
	// of the input document has been read.
	DefaultNumPredict = 512  // generation ceiling; plenty for one small JSON object
	defaultNumCtx     = 4096 // prompt (~2k chars of German OCR text is ~1k tokens) + the above
)

type chatMessage struct {
	Role    string   `json:"role"`
	Content string   `json:"content"`
	Images  []string `json:"images,omitempty"`
}

type chatRequest struct {
	Messages []chatMessage `json:"messages"`
	Model    string        `json:"model"`
	Stream   bool          `json:"stream"`
	Format   string        `json:"format,omitempty"`
	// Think disables "thinking" output for models that support it (e.g. the
	// qwen3 family). Without this, a reasoning-capable model can spend its
	// entire NumPredict budget on hidden chain-of-thought and hit the length
	// cutoff before emitting any of the actual response text, which is
	// exactly what produces the empty-response failure handled below — we
	// want the token budget spent on the extraction/suggestion output, not
	// on deliberation.
	Think   bool `json:"think"`
	Options struct {
		Temperature float64 `json:"temperature"`
		NumPredict  int     `json:"num_predict,omitempty"`
		NumCtx      int     `json:"num_ctx,omitempty"`
	} `json:"options"`
}

type chatResponse struct {
	Message struct {
		Content  string `json:"content"`
		Thinking string `json:"thinking"`
	} `json:"message"`
	Done            bool   `json:"done"`
	DoneReason      string `json:"done_reason"`
	EvalCount       int    `json:"eval_count"`
	PromptEvalCount int    `json:"prompt_eval_count"`
}

// Exchange is one chat call as it happened: what was asked, with which
// settings, and what came back. It is kept with a suggestion so the prompts
// can be judged (and improved) against the model's actual answers.
type Exchange struct {
	Model  string
	Prompt string
	Images int // page images sent along (their content is not kept)
	// Options are the request's settings besides the prompt, by their
	// Ollama names: format, think, temperature, num_predict, num_ctx.
	Options map[string]any

	Response       string // the response text, exactly as the model wrote it
	Thinking       string // hidden "thinking" output, if the model produced any
	DoneReason     string // why generation stopped: "stop", "length", ...
	PromptTokens   int    // tokens the prompt took (prompt_eval_count)
	ResponseTokens int    // tokens generated (eval_count)
	Duration       time.Duration
}

// Generate calls /api/chat with an optional set of page images and returns
// the raw text response. If jsonMode is true, Ollama is asked to constrain
// output to a valid JSON object.
//
// /api/chat rather than the older /api/generate: on reasoning-capable
// models (the qwen3 family, used here as the vision/text model), /api/
// generate applies its chat template with think disabled in a way that
// never emits the token Ollama's JSON-format masking waits for, so the
// response comes back completely empty (eval_count=0) even though the
// request is otherwise identical — a known Ollama bug specific to that
// endpoint. /api/chat's own templating doesn't hit it.
//
// The request streams rather than waiting for one complete-response body:
// a vision-model call here can run for minutes on CPU, and streaming is
// what lets onProgress (if non-nil) report tokens generated so far plus the
// response text accumulated up to that point, called once per chunk
// received — enough for a caller to show the output being written live.
// onProgress may be nil when the caller has nothing to report it to.
func (c *Client) Generate(ctx context.Context, model, prompt string, images [][]byte, jsonMode bool, onProgress func(tokens int, textSoFar string)) (string, error) {
	ex, err := c.Chat(ctx, model, prompt, images, jsonMode, onProgress)
	if err != nil {
		return "", err
	}
	return ex.Response, nil
}

// Chat is Generate returning the whole exchange instead of just the text.
// The exchange is filled in as far as the call got, also when it fails, so
// a failed call can be looked into as well.
func (c *Client) Chat(ctx context.Context, model, prompt string, images [][]byte, jsonMode bool, onProgress func(tokens int, textSoFar string)) (ex Exchange, err error) {
	started := time.Now()
	ex = Exchange{Model: model, Prompt: prompt, Images: len(images)}
	defer func() { ex.Duration = time.Since(started) }()

	msg := chatMessage{Role: "user", Content: prompt}
	for _, img := range images {
		msg.Images = append(msg.Images, base64.StdEncoding.EncodeToString(img))
	}

	req := chatRequest{
		Messages: []chatMessage{msg},
		Model:    model,
		Stream:   true,
		Think:    false,
	}
	if jsonMode {
		req.Format = "json"
	}
	req.Options.Temperature = 0
	req.Options.NumPredict = DefaultNumPredict
	req.Options.NumCtx = defaultNumCtx
	ex.Options = map[string]any{"think": req.Think, "temperature": req.Options.Temperature,
		"num_predict": req.Options.NumPredict, "num_ctx": req.Options.NumCtx}
	if req.Format != "" {
		ex.Options["format"] = req.Format
	}

	body, err := json.Marshal(req)
	if err != nil {
		return ex, fmt.Errorf("marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return ex, fmt.Errorf("build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return ex, fmt.Errorf("call ollama (is it running on %s?): %w", c.BaseURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return ex, fmt.Errorf("ollama returned %s: %s", resp.Status, string(respBody))
	}

	var text strings.Builder
	var thinking strings.Builder
	var final chatResponse
	tokens := 0

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var chunk chatResponse
		if err := json.Unmarshal(line, &chunk); err != nil {
			return ex, fmt.Errorf("decode streamed response: %w", err)
		}
		text.WriteString(chunk.Message.Content)
		thinking.WriteString(chunk.Message.Thinking)
		ex.Response, ex.Thinking = text.String(), thinking.String()
		tokens++
		if onProgress != nil {
			onProgress(tokens, text.String())
		}
		if chunk.Done {
			final = chunk
			ex.DoneReason, ex.PromptTokens, ex.ResponseTokens = chunk.DoneReason, chunk.PromptEvalCount, chunk.EvalCount
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return ex, fmt.Errorf("read streamed response: %w", err)
	}

	response := text.String()

	// Ollama can finish generation with a genuinely empty response body even
	// though generation happened. Surface *why* here (done_reason/
	// eval_count), since by the time the caller tries to JSON-parse an
	// empty string, that context is gone and all they see is "unexpected
	// end of JSON input".
	if strings.TrimSpace(response) == "" {
		var hint string
		switch {
		case final.EvalCount == 0:
			hint = "the model generated no tokens at all (it may still be loading, or the request shape isn't supported)"
		case final.DoneReason == "length" && thinking.Len() > 0:
			hint = fmt.Sprintf("the model spent its entire length/context budget (num_predict=%d, num_ctx=%d) on hidden \"thinking\" output and never reached the actual response, even with think disabled — this model may not honor that setting",
				req.Options.NumPredict, req.Options.NumCtx)
		case final.DoneReason == "length":
			hint = fmt.Sprintf("tokens were generated but cut off by the length/context limit (num_predict=%d, num_ctx=%d) before completing — "+
				"Ollama's non-streaming response can come back empty when a length cutoff happens instead of a natural stop",
				req.Options.NumPredict, req.Options.NumCtx)
		default:
			hint = "tokens were generated but the response text still came back empty — unexpected"
		}
		return ex, fmt.Errorf("ollama returned an empty response for model %q (done_reason=%q, eval_count=%d): %s",
			model, final.DoneReason, final.EvalCount, hint)
	}

	return ex, nil
}

type embedRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
}

type embedResponse struct {
	Embedding []float32 `json:"embedding"`
}

const (
	// maxEmbedChars is the first-attempt cap on text sent to the embedding
	// model. Embedding models have a small context window (often 2048
	// tokens) and Ollama rejects longer input outright instead of cutting
	// it, so a multi-page scan would otherwise fail. The start of a document
	// carries what identifies it (sender, subject, type), so cropping the
	// tail costs little retrieval quality.
	maxEmbedChars = 6000
	// minEmbedChars stops the shrink-and-retry loop: if even this much text
	// doesn't fit, the problem isn't the text length.
	minEmbedChars = 400
)

// Embed returns the embedding vector for text using the given embedding
// model. Text longer than the model's context is cropped: first to
// maxEmbedChars, then, if Ollama still reports the input as too long
// (token count per character varies by language, OCR noise and model),
// halved and retried until it fits.
func (c *Client) Embed(ctx context.Context, model, text string) ([]float32, error) {
	runes := []rune(text)
	if len(runes) > maxEmbedChars {
		runes = runes[:maxEmbedChars]
	}

	for {
		emb, err := c.embedOnce(ctx, model, string(runes))
		var tooLong *contextLengthError
		if !errors.As(err, &tooLong) || len(runes) <= minEmbedChars {
			return emb, err
		}
		runes = runes[:max(len(runes)/2, minEmbedChars)]
	}
}

// contextLengthError is Ollama's "input length exceeds the context length"
// rejection, kept distinguishable so Embed can retry with less text.
type contextLengthError struct{ msg string }

func (e *contextLengthError) Error() string { return e.msg }

func (c *Client) embedOnce(ctx context.Context, model, text string) ([]float32, error) {
	body, err := json.Marshal(embedRequest{Model: model, Prompt: text})
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("call ollama (is it running on %s?): %w", c.BaseURL, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("ollama returned %s: %s", resp.Status, string(respBody))
		if strings.Contains(string(respBody), "exceeds the context length") {
			return nil, &contextLengthError{msg}
		}
		return nil, errors.New(msg)
	}

	var er embedResponse
	if err := json.Unmarshal(respBody, &er); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	return er.Embedding, nil
}

type tagsResponse struct {
	Models []struct {
		Name string `json:"name"`
	} `json:"models"`
}

// Tags lists the models currently pulled on this Ollama server, for
// populating a model picker.
func (c *Client) Tags(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/tags", nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call ollama (is it running on %s?): %w", c.BaseURL, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama returned %s: %s", resp.Status, string(body))
	}

	var tr tagsResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	names := make([]string, len(tr.Models))
	for i, m := range tr.Models {
		names[i] = m.Name
	}
	return names, nil
}
