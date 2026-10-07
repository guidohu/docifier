// Package ocr is a minimal client for the docifier-ocr sidecar (see
// /ocrservice): posts one rendered page image and gets back its recognized
// plain text, so the Go side never needs a Python/PyTorch runtime of its
// own for OCR.
package ocr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"time"
)

type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// Surya's recognition model runs on CPU in the common case (no GPU
// passthrough on macOS Docker Desktop; see docker-compose.yml), so a dense
// page can take tens of seconds — generous but not open-ended.
const requestTimeout = 5 * time.Minute

func New(baseURL string) *Client {
	return &Client{BaseURL: baseURL, HTTP: &http.Client{Timeout: requestTimeout}}
}

type recognizeResponse struct {
	Text string `json:"text"`
}

// Recognize sends one page image (PNG) to the OCR sidecar and returns its
// recognized plain text.
func (c *Client) Recognize(ctx context.Context, png []byte) (string, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", "page.png")
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	if _, err := part.Write(png); err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	if err := w.Close(); err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/ocr", &body)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("call ocr service (is it running on %s?): %w", c.BaseURL, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ocr service returned %s: %s", resp.Status, string(respBody))
	}

	var rr recognizeResponse
	if err := json.Unmarshal(respBody, &rr); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}
	return rr.Text, nil
}
