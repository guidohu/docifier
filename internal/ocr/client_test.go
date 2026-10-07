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
