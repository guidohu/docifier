// Package ollama is a minimal client for the local Ollama HTTP API:
// vision/text generation and embeddings, nothing else.
package ollama

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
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
// under 15 tokens/sec, and with NumPredict allowing up to defaultNumPredict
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

// Ollama's own defaults here are tuned for short chat replies, not a JSON
// object containing a full-page document transcription plus page images
// (which themselves consume a non-trivial number of context tokens). Too
// small a budget on either axis makes generation stop early on a length
// cutoff, which — confirmed in practice — comes back as an empty
// "response" field rather than a truncated one, losing the output entirely.
const (
	defaultNumPredict = 4096  // generation ceiling; plenty for one JSON object
	defaultNumCtx     = 16384 // prompt + up to a few page images + the above
)

type generateRequest struct {
	Model   string   `json:"model"`
	Prompt  string   `json:"prompt"`
	Images  []string `json:"images,omitempty"`
	Stream  bool     `json:"stream"`
	Format  string   `json:"format,omitempty"`
	// Think disables "thinking" output for models that support it (e.g. the
	// qwen3 family). Without this, a reasoning-capable model can spend its
	// entire NumPredict budget on hidden chain-of-thought and hit the length
	// cutoff before emitting any of the actual "response" text, which is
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

type generateResponse struct {
	Response   string `json:"response"`
	Thinking   string `json:"thinking"`
	Done       bool   `json:"done"`
	DoneReason string `json:"done_reason"`
	EvalCount  int    `json:"eval_count"`
}

// Generate calls /api/generate with an optional set of page images and
// returns the raw text response. If jsonMode is true, Ollama is asked to
// constrain output to a valid JSON object.
//
// The request streams rather than waiting for one complete-response body:
// a vision-model call here can run for minutes on CPU, and streaming is
// what lets onProgress (if non-nil) report tokens generated so far, called
// once per chunk received. onProgress may be nil when the caller has
// nothing to report it to.
func (c *Client) Generate(ctx context.Context, model, prompt string, images [][]byte, jsonMode bool, onProgress func(tokens int)) (string, error) {
	req := generateRequest{
		Model:  model,
		Prompt: prompt,
		Stream: true,
		Think:  false,
	}
	if jsonMode {
		req.Format = "json"
	}
	for _, img := range images {
		req.Images = append(req.Images, base64.StdEncoding.EncodeToString(img))
	}
	req.Options.Temperature = 0
	req.Options.NumPredict = defaultNumPredict
	req.Options.NumCtx = defaultNumCtx

	body, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/generate", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("call ollama (is it running on %s?): %w", c.BaseURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("ollama returned %s: %s", resp.Status, string(respBody))
	}

	var text strings.Builder
	var thinking strings.Builder
	var final generateResponse
	tokens := 0

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var chunk generateResponse
		if err := json.Unmarshal(line, &chunk); err != nil {
			return "", fmt.Errorf("decode streamed response: %w", err)
		}
		text.WriteString(chunk.Response)
		thinking.WriteString(chunk.Thinking)
		tokens++
		if onProgress != nil {
			onProgress(tokens)
		}
		if chunk.Done {
			final = chunk
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read streamed response: %w", err)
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
		return "", fmt.Errorf("ollama returned an empty response for model %q (done_reason=%q, eval_count=%d): %s",
			model, final.DoneReason, final.EvalCount, hint)
	}

	return response, nil
}

type embedRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
}

type embedResponse struct {
	Embedding []float32 `json:"embedding"`
}

// Embed returns the embedding vector for text using the given embedding model.
func (c *Client) Embed(ctx context.Context, model, text string) ([]float32, error) {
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
		return nil, fmt.Errorf("ollama returned %s: %s", resp.Status, string(respBody))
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
