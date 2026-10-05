// Package ollama is a minimal client for the local Ollama HTTP API:
// vision/text generation and embeddings, nothing else.
package ollama

import (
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

func New(baseURL string) *Client {
	return &Client{
		BaseURL: baseURL,
		HTTP:    &http.Client{Timeout: 5 * time.Minute},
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
	Options struct {
		Temperature float64 `json:"temperature"`
		NumPredict  int     `json:"num_predict,omitempty"`
		NumCtx      int     `json:"num_ctx,omitempty"`
	} `json:"options"`
}

type generateResponse struct {
	Response   string `json:"response"`
	Done       bool   `json:"done"`
	DoneReason string `json:"done_reason"`
	EvalCount  int    `json:"eval_count"`
}

// Generate calls /api/generate with an optional set of page images and
// returns the raw text response. If jsonMode is true, Ollama is asked to
// constrain output to a valid JSON object.
func (c *Client) Generate(ctx context.Context, model, prompt string, images [][]byte, jsonMode bool) (string, error) {
	req := generateRequest{
		Model:  model,
		Prompt: prompt,
		Stream: false,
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

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ollama returned %s: %s", resp.Status, string(respBody))
	}

	var gr generateResponse
	if err := json.Unmarshal(respBody, &gr); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}

	// Ollama can return HTTP 200 with a genuinely empty response body even
	// though generation happened. Surface *why* here (done_reason/
	// eval_count), since by the time the caller tries to JSON-parse an
	// empty string, that context is gone and all they see is "unexpected
	// end of JSON input".
	if strings.TrimSpace(gr.Response) == "" {
		var hint string
		switch {
		case gr.EvalCount == 0:
			hint = "the model generated no tokens at all (it may still be loading, or the request shape isn't supported)"
		case gr.DoneReason == "length":
			hint = fmt.Sprintf("tokens were generated but cut off by the length/context limit (num_predict=%d, num_ctx=%d) before completing — "+
				"Ollama's non-streaming response can come back empty when a length cutoff happens instead of a natural stop",
				req.Options.NumPredict, req.Options.NumCtx)
		default:
			hint = "tokens were generated but the response text still came back empty — unexpected"
		}
		return "", fmt.Errorf("ollama returned an empty response for model %q (done_reason=%q, eval_count=%d): %s",
			model, gr.DoneReason, gr.EvalCount, hint)
	}

	return gr.Response, nil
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
