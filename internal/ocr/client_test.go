package ocr

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte("models still loading"))
	}))
	defer srv.Close()

	c := New(srv.URL)
	_, err := c.Recognize(context.Background(), []byte{1, 2, 3})
	if err == nil || !strings.Contains(err.Error(), "models still loading") {
		t.Fatalf("expected error to surface the server's error body, got: %v", err)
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
