package ocr

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRecognizeReturnsText(t *testing.T) {
	var gotContentType string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotContentType = r.Header.Get("Content-Type")
		file, _, err := r.FormFile("file")
		if err != nil {
			t.Fatalf("read multipart file: %v", err)
		}
		defer file.Close()
		gotBody, _ = io.ReadAll(file)
		w.Write([]byte(`{"text":"hello world"}`))
	}))
	defer srv.Close()

	c := New(srv.URL)
	got, err := c.Recognize(context.Background(), []byte{1, 2, 3})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "hello world" {
		t.Errorf("got %q", got)
	}
	if !strings.HasPrefix(gotContentType, "multipart/form-data") {
		t.Errorf("expected a multipart request, got Content-Type %q", gotContentType)
	}
	if string(gotBody) != "\x01\x02\x03" {
		t.Errorf("expected the image bytes to be sent as-is, got %v", gotBody)
	}
}

func TestRecognizeHTTPErrorStatus(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("page too large"))
	}))
	defer srv.Close()

	c := New(srv.URL)
	_, err := c.Recognize(context.Background(), []byte{1, 2, 3})
	if err == nil || !strings.Contains(err.Error(), "page too large") {
		t.Fatalf("expected error to surface the server's error body, got: %v", err)
	}
	if requests != 1 {
		t.Errorf("a 500 is about the pages, not to be retried; got %d requests", requests)
	}
}

func quickRetries(c *Client) *Client {
	c.WaitFor, c.RetryEvery = 2*time.Second, 10*time.Millisecond
	return c
}

func TestRecognizeWaitsWhileServiceUnavailable(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte(`{"detail":"the xpu stopped working; the OCR service is restarting"}`))
			return
		}
		w.Write([]byte(`{"text":"back again"}`))
	}))
	defer srv.Close()

	got, err := quickRetries(New(srv.URL)).Recognize(context.Background(), []byte{1, 2, 3})
	if err != nil || got != "back again" {
		t.Fatalf("got %q, %v", got, err)
	}
	if requests != 3 {
		t.Errorf("got %d requests, want 3", requests)
	}
}

func TestRecognizeWaitsWhileServiceDown(t *testing.T) {
	// A port that refuses connections until the "restarted" server
	// listens on it.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"text":"back again"}`))
	}))
	go func() {
		time.Sleep(100 * time.Millisecond)
		l, err := net.Listen("tcp", addr)
		if err != nil {
			t.Error(err)
			return
		}
		srv.Listener = l
		srv.Start()
	}()
	defer func() { time.Sleep(150 * time.Millisecond); srv.Close() }()

	got, err := quickRetries(New("http://"+addr)).Recognize(context.Background(), []byte{1, 2, 3})
	if err != nil || got != "back again" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestRecognizeGivesUpOnUnavailableService(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte(`{"detail":"models still loading"}`))
	}))
	defer srv.Close()

	c := New(srv.URL)
	c.WaitFor, c.RetryEvery = 50*time.Millisecond, 10*time.Millisecond
	_, err := c.Recognize(context.Background(), []byte{1, 2, 3})
	if err == nil || !strings.Contains(err.Error(), "models still loading") {
		t.Fatalf("expected the last error once the wait is over, got: %v", err)
	}
}

func TestRecognizeStopsWaitingWhenCancelled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := New(srv.URL).Recognize(ctx, []byte{1, 2, 3})
	if err == nil {
		t.Fatal("expected an error")
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("kept waiting after the context ended: %s", time.Since(start))
	}
}

func TestRecognizeBatchSendsAllPagesInOneRequest(t *testing.T) {
	requests := 0
	var got [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/ocr/batch" {
			t.Errorf("expected /ocr/batch, got %s", r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("parse multipart: %v", err)
		}
		for _, fh := range r.MultipartForm.File["files"] {
			f, _ := fh.Open()
			b, _ := io.ReadAll(f)
			f.Close()
			got = append(got, b)
		}
		w.Write([]byte(`{"texts":["one","two"]}`))
	}))
	defer srv.Close()

	texts, err := New(srv.URL).RecognizeBatch(context.Background(), [][]byte{{1}, {2}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if requests != 1 {
		t.Errorf("expected one request, got %d", requests)
	}
	if len(got) != 2 || got[0][0] != 1 || got[1][0] != 2 {
		t.Errorf("expected both images in order, got %v", got)
	}
	if strings.Join(texts, "|") != "one|two" {
		t.Errorf("got %q", texts)
	}
}

func TestRecognizeBatchFallsBackToSinglePagesOnOldService(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path != "/ocr" {
			http.NotFound(w, r)
			return
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			t.Fatalf("read multipart file: %v", err)
		}
		b, _ := io.ReadAll(file)
		w.Write([]byte(`{"text":"page ` + string('0'+b[0]) + `"}`))
	}))
	defer srv.Close()

	texts, err := New(srv.URL).RecognizeBatch(context.Background(), [][]byte{{1}, {2}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Join(texts, "|") != "page 1|page 2" {
		t.Errorf("got %q", texts)
	}
	if strings.Join(paths, " ") != "/ocr/batch /ocr /ocr" {
		t.Errorf("expected a batch attempt then one request per page, got %v", paths)
	}
}

func TestRecognizeBatchRejectsWrongNumberOfTexts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"texts":["only one"]}`))
	}))
	defer srv.Close()

	_, err := New(srv.URL).RecognizeBatch(context.Background(), [][]byte{{1}, {2}})
	if err == nil || !strings.Contains(err.Error(), "1 texts for 2 pages") {
		t.Fatalf("expected a count mismatch error, got: %v", err)
	}
}

// The sidecar reads one request at a time; calls made together must wait
// their turn in the client, so their deadlines don't run out queued there.
func TestCallsReachTheSidecarOneAtATime(t *testing.T) {
	var mu sync.Mutex
	inFlight, most := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		inFlight++
		most = max(most, inFlight)
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		inFlight--
		mu.Unlock()
		w.Write([]byte(`{"texts":["a"],"pages":[{"text":"a"}]}`))
	}))
	defer srv.Close()

	c := New(srv.URL)
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.RecognizeBatch(context.Background(), [][]byte{{1}}); err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()
	if most != 1 {
		t.Errorf("%d calls reached the sidecar at once, want 1", most)
	}
}

func TestQueueHookTellsWhileACallWaitsForItsTurn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"texts":["a"],"pages":[{"text":"a"}]}`))
	}))
	defer srv.Close()
	c := New(srv.URL)

	var mu sync.Mutex
	var got []bool
	ctx := WithQueueHook(context.Background(), func(waiting bool) {
		mu.Lock()
		got = append(got, waiting)
		mu.Unlock()
	})

	// Its turn comes at once: the hook isn't called.
	if _, err := c.RecognizeBatch(ctx, [][]byte{{1}}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("hook called %v for a call that didn't wait", got)
	}

	// Another call is being read: waiting, then its turn.
	c.slot <- struct{}{}
	done := make(chan error)
	go func() {
		_, err := c.RecognizeBatch(ctx, [][]byte{{1}})
		done <- err
	}()
	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	<-c.slot
	if err := <-done; err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 2 || !got[0] || got[1] {
		t.Errorf("hook calls = %v, want [true false]", got)
	}
}

func TestWaitingForTheSidecarEndsWithTheContext(t *testing.T) {
	c := New("http://unused.invalid")
	c.slot <- struct{}{} // another call is being read
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := c.RecognizeBatch(ctx, [][]byte{{1}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected the context's error, got: %v", err)
	}
}

func TestWaitsWhileTheSidecarIsBusyWithOtherPages(t *testing.T) {
	// Still reading a call that timed out here: "busy" for longer than
	// both the wait for an unavailable sidecar and the call's own timeout
	// would allow.
	busyUntil := time.Now().Add(150 * time.Millisecond)
	var sawHeader bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawHeader = r.Header.Get("X-Reject-When-Busy") == "1"
		if time.Now().Before(busyUntil) {
			w.WriteHeader(http.StatusTooManyRequests)
			w.Write([]byte(`{"detail":"busy reading other pages"}`))
			return
		}
		w.Write([]byte(`{"texts":["read"],"pages":[{"text":"read"}]}`))
	}))
	defer srv.Close()

	c := New(srv.URL)
	c.WaitFor, c.RetryEvery = 20*time.Millisecond, 10*time.Millisecond
	got, err := c.RecognizeBatch(context.Background(), [][]byte{{1}})
	if err != nil || len(got) != 1 || got[0] != "read" {
		t.Fatalf("got %q, %v", got, err)
	}
	if !sawHeader {
		t.Error("the request did not ask the sidecar to reject it while busy")
	}
}

func TestWaitingWhileTheSidecarIsBusyEndsWithTheContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	c := New(srv.URL)
	c.RetryEvery = 10 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := c.RecognizeBatch(ctx, [][]byte{{1}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected the context's error, got: %v", err)
	}
}
