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
	"log"
	"mime/multipart"
	"net/http"
	"time"
)

type Client struct {
	BaseURL string
	HTTP    *http.Client
	// How long an OCR call waits for an unavailable sidecar to come back
	// (see post), and how often it tries again meanwhile.
	WaitFor    time.Duration
	RetryEvery time.Duration

	// slot lets one OCR call at a time through to the sidecar. It reads
	// one request at a time anyway (its models keep per-call state), so
	// more only queue up there — and while queued there, their deadline
	// (pageTimeout per page) would run out behind the other documents'
	// pages: several files arriving together would fail with "context
	// deadline exceeded" though each one alone reads in time. Queued here
	// instead, a call's deadline only starts once it is sent.
	slot chan struct{}
}

// The sidecar restarts after its GPU stopped working; loading the models
// again takes a minute or two, longer on a slow disk.
const (
	defaultWaitFor    = 10 * time.Minute
	defaultRetryEvery = 5 * time.Second
)

// Surya's recognition model runs on CPU in the common case (no GPU
// passthrough on macOS Docker Desktop; see docker-compose.yml), so a dense
// page can take tens of seconds — generous but not open-ended. A batch gets
// this much per page.
const pageTimeout = 5 * time.Minute

func New(baseURL string) *Client {
	// No client-wide timeout: each call sets its own, scaled to its pages.
	return &Client{
		BaseURL: baseURL, HTTP: &http.Client{},
		WaitFor: defaultWaitFor, RetryEvery: defaultRetryEvery,
		slot: make(chan struct{}, 1),
	}
}

type recognizeResponse struct {
	Text string `json:"text"`
}

type recognizeBatchResponse struct {
	Texts []string `json:"texts"`
	// Pages is missing from sidecars that predate text layers.
	Pages []Page `json:"pages"`
}

// Line is one line of text the OCR engine read, with where it was read:
// BBox is [x0, y0, x1, y1] in pixels of the page image, origin top left.
type Line struct {
	Text string     `json:"text"`
	BBox [4]float64 `json:"bbox"`
}

// Page is what the OCR engine read on one page image: its text, and the
// lines it is made of with their positions, for a text layer (see
// AddTextLayer). Width and Height are the image's size in pixels.
type Page struct {
	Text   string `json:"text"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Lines  []Line `json:"lines"`
}

// LayerPage is one page of a PDF to give a text layer: Index is the page's
// 0-based number in the PDF, and the rest is what OCR read on its image.
type LayerPage struct {
	Index int `json:"page"`
	Page
}

// ErrUnsupportedPDF means the sidecar won't add a text layer to this PDF
// without harming it (it is encrypted or signed, for example).
var ErrUnsupportedPDF = errors.New("this PDF can't be given a text layer")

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

// RecognizeLayout is RecognizeBatch with each page's lines and their
// positions as well, which a text layer is made from. It needs a sidecar
// that returns them (no fallback to older ones).
func (c *Client) RecognizeLayout(ctx context.Context, pngs [][]byte) ([]Page, error) {
	if len(pngs) == 0 {
		return nil, nil
	}
	var rr recognizeBatchResponse
	err := c.post(ctx, "/ocr/batch", "files", pngs, &rr)
	if errors.Is(err, errNoBatchEndpoint) || (err == nil && rr.Pages == nil) {
		return nil, errors.New("the OCR service is too old to report where text is on the page — update the docifier-ocr image")
	}
	if err != nil {
		return nil, err
	}
	if len(rr.Pages) != len(pngs) {
		return nil, fmt.Errorf("ocr service returned %d pages for %d images", len(rr.Pages), len(pngs))
	}
	return rr.Pages, nil
}

// textLayerTimeout bounds one AddTextLayer call. Writing the layer is quick
// next to OCR (no models involved), but the whole PDF goes both ways.
const textLayerTimeout = 5 * time.Minute

// AddTextLayer sends a PDF and what OCR read on some of its pages, and gets
// back the PDF with an invisible text layer on those pages, so it can be
// searched and its text copied. The scanned images are left as they are.
// It fails with ErrUnsupportedPDF for a PDF the sidecar won't change.
func (c *Client) AddTextLayer(ctx context.Context, pdf []byte, pages []LayerPage) ([]byte, error) {
	layout, err := json.Marshal(map[string][]LayerPage{"pages": pages})
	if err != nil {
		return nil, fmt.Errorf("encode layout: %w", err)
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", "document.pdf")
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	if _, err := part.Write(pdf); err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	if err := w.WriteField("layout", string(layout)); err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	ans, err := c.call(ctx, "/pdf/text-layer", w.FormDataContentType(), body.Bytes(), textLayerTimeout)
	if err != nil {
		return nil, err
	}
	respBody := ans.body
	switch ans.code {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, errors.New("the OCR service can't add text layers yet — update the docifier-ocr image")
	case http.StatusUnprocessableEntity:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedPDF, detail(respBody))
	default:
		return nil, fmt.Errorf("ocr service returned %s: %s", ans.status, detail(respBody))
	}
	if !bytes.HasPrefix(respBody, []byte("%PDF")) {
		return nil, errors.New("ocr service did not return a PDF")
	}
	return respBody, nil
}

// detail is the message in a FastAPI error body ({"detail": "..."}), or the
// body itself.
func detail(body []byte) string {
	var e struct {
		Detail string `json:"detail"`
	}
	if json.Unmarshal(body, &e) == nil && e.Detail != "" {
		return e.Detail
	}
	return string(body)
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

	if err := c.take(ctx); err != nil {
		return err
	}
	defer c.release()
	ans, err := c.call(ctx, path, w.FormDataContentType(), body.Bytes(), pageTimeout*time.Duration(len(pngs)))
	if err != nil {
		return err
	}
	if ans.code == http.StatusNotFound && path != "/ocr" {
		return errNoBatchEndpoint
	}
	if ans.code != http.StatusOK {
		return fmt.Errorf("ocr service returned %s: %s", ans.status, string(ans.body))
	}
	if err := json.Unmarshal(ans.body, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

type queueHookKey struct{}

// WithQueueHook returns ctx carrying fn, which OCR calls made with it call
// with true when they have to wait for another call to finish first (see
// Client.slot), and with false once their turn has come. A call that gets
// its turn at once calls neither.
func WithQueueHook(ctx context.Context, fn func(waiting bool)) context.Context {
	return context.WithValue(ctx, queueHookKey{}, fn)
}

// take waits for c.slot, telling ctx's queue hook while it does.
func (c *Client) take(ctx context.Context) error {
	if c.slot == nil {
		return nil
	}
	select {
	case c.slot <- struct{}{}:
		return nil
	default:
	}
	hook, _ := ctx.Value(queueHookKey{}).(func(bool))
	if hook != nil {
		hook(true)
	}
	select {
	case c.slot <- struct{}{}:
		if hook != nil {
			hook(false)
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for the ocr service: %w", ctx.Err())
	}
}

func (c *Client) release() {
	if c.slot != nil {
		<-c.slot
	}
}

// answer is the sidecar's response to a call.
type answer struct {
	code   int
	status string
	body   []byte
}

// rejectWhenBusy is the header that asks the sidecar to answer 429 at once
// while it is still reading another call's pages, instead of queueing this
// one behind them with its timeout running. That happens after a call
// timed out here: the sidecar can't stop reading it, and the next call
// would wait for it there. Sidecars that predate the header queue it.
const rejectWhenBusy = "X-Reject-When-Busy"

// call POSTs body to path, each attempt bounded by timeout. While the
// sidecar is unavailable (not answering, or 503: still loading its models,
// or restarting — it does so every few hundred pages on a GPU, and when its
// GPU stopped working) it waits and tries again, up to c.WaitFor, so
// documents queued meanwhile are read once it is back instead of failing
// one after another. While it is busy with other pages (429) it waits as
// long as ctx allows: the timeout is for reading these pages, and they
// haven't been started yet.
func (c *Client) call(ctx context.Context, path, contentType string, body []byte, timeout time.Duration) (answer, error) {
	giveUp := time.Now().Add(c.WaitFor)
	loggedUnavailable, loggedBusy := false, false
	for {
		ans, err := c.callOnce(ctx, path, contentType, body, timeout)
		if err == nil && ans.code == http.StatusTooManyRequests {
			if !loggedBusy {
				log.Printf("ocr service is still reading other pages; waiting for it")
				loggedBusy = true
			}
			if err := c.pause(ctx); err != nil {
				return answer{}, fmt.Errorf("wait for the ocr service: %w", err)
			}
			continue
		}
		if err == nil && ans.code == http.StatusServiceUnavailable {
			err = unavailableError{fmt.Errorf("ocr service returned %s: %s", ans.status, detail(ans.body))}
		}
		var u unavailableError
		if !errors.As(err, &u) {
			return ans, err
		}
		if !time.Now().Before(giveUp) {
			return answer{}, err
		}
		if !loggedUnavailable {
			log.Printf("%v; waiting for it (up to %s)", err, time.Until(giveUp).Round(time.Second))
			loggedUnavailable = true
		}
		if c.pause(ctx) != nil {
			return answer{}, err
		}
	}
}

// pause waits c.RetryEvery before call tries again, or until ctx ends.
func (c *Client) pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(c.RetryEvery):
		return nil
	}
}

// unavailableError means the sidecar can't take requests right now, but
// may again soon.
type unavailableError struct{ err error }

func (e unavailableError) Error() string { return e.err.Error() }
func (e unavailableError) Unwrap() error { return e.err }

// callOnce is one attempt of call.
func (c *Client) callOnce(ctx context.Context, path, contentType string, body []byte, timeout time.Duration) (answer, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return answer{}, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set(rejectWhenBusy, "1")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		err = fmt.Errorf("call ocr service (is it running on %s?): %w", c.BaseURL, err)
		if ctx.Err() == nil {
			// Not answering at all (refused, reset, name not found while
			// its container restarts), rather than too slow.
			return answer{}, unavailableError{err}
		}
		return answer{}, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return answer{}, fmt.Errorf("read response: %w", err)
	}
	return answer{code: resp.StatusCode, status: resp.Status, body: respBody}, nil
}
