// Package ocr is a minimal client for the docifier-ocr sidecar (see
// /ocrservice): posts rendered page images and gets back their recognized
// plain text, so the Go side never needs a Python/PyTorch runtime of its
// own for OCR.
package ocr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
// page can take tens of seconds — generous but not open-ended. A batch gets
// this much per page.
const pageTimeout = 5 * time.Minute

func New(baseURL string) *Client {
	// No client-wide timeout: each call sets its own, scaled to its pages.
	return &Client{BaseURL: baseURL, HTTP: &http.Client{}}
}

type recognizeResponse struct {
	Text string `json:"text"`
}

type recognizeBatchResponse struct {
	Texts []string `json:"texts"`
}

// errNoBatchEndpoint means the sidecar predates /ocr/batch.
var errNoBatchEndpoint = errors.New("ocr service has no batch endpoint")

// Health checks that the sidecar is up and answering (GET /health). It is
// quick by design: the UI shows the result as the OCR engine's status.
func (c *Client) Health(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/health", nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("OCR service not reachable at %s", c.BaseURL)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("OCR service answered %s", resp.Status)
	}
	return nil
}

// Recognize sends one page image (PNG) to the OCR sidecar and returns its
// recognized plain text.
func (c *Client) Recognize(ctx context.Context, png []byte) (string, error) {
	var rr recognizeResponse
	if err := c.post(ctx, "/ocr", "file", [][]byte{png}, &rr); err != nil {
		return "", err
	}
	return rr.Text, nil
}

// RecognizeBatch sends several page images (PNG) in one request and returns
// their texts in the same order. The sidecar runs them through its models
// together, which uses the CPU or GPU better than one request per page.
// Against an older sidecar without the batch endpoint it falls back to one
// request per page.
func (c *Client) RecognizeBatch(ctx context.Context, pngs [][]byte) ([]string, error) {
	if len(pngs) == 0 {
		return nil, nil
	}
	var rr recognizeBatchResponse
	err := c.post(ctx, "/ocr/batch", "files", pngs, &rr)
	if errors.Is(err, errNoBatchEndpoint) {
		texts := make([]string, len(pngs))
		for i, png := range pngs {
			if texts[i], err = c.Recognize(ctx, png); err != nil {
				return nil, fmt.Errorf("page %d: %w", i+1, err)
			}
		}
		return texts, nil
	}
	if err != nil {
		return nil, err
	}
	if len(rr.Texts) != len(pngs) {
		return nil, fmt.Errorf("ocr service returned %d texts for %d pages", len(rr.Texts), len(pngs))
	}
	return rr.Texts, nil
}

// post sends the images as multipart form files under field and decodes the
// JSON response into out.
func (c *Client) post(ctx context.Context, path, field string, pngs [][]byte, out any) error {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for i, png := range pngs {
		part, err := w.CreateFormFile(field, fmt.Sprintf("page%d.png", i+1))
		if err != nil {
			return fmt.Errorf("build request: %w", err)
		}
		if _, err := part.Write(png); err != nil {
			return fmt.Errorf("build request: %w", err)
		}
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("build request: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, pageTimeout*time.Duration(len(pngs)))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, &body)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("call ocr service (is it running on %s?): %w", c.BaseURL, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound && path != "/ocr" {
		return errNoBatchEndpoint
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ocr service returned %s: %s", resp.Status, string(respBody))
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}
