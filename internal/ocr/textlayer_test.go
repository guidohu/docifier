package ocr

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRecognizeLayoutReturnsLinesWithPositions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"texts":["Hallo"],"pages":[{"text":"Hallo","width":1240,"height":1754,"lines":[{"text":"Hallo","bbox":[10,20,110,40]}]}]}`))
	}))
	defer srv.Close()

	pages, err := New(srv.URL).RecognizeLayout(context.Background(), [][]byte{[]byte("png")})
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 1 || pages[0].Width != 1240 || len(pages[0].Lines) != 1 || pages[0].Lines[0].BBox != [4]float64{10, 20, 110, 40} {
		t.Errorf("pages = %+v", pages)
	}
}

func TestRecognizeLayoutExplainsAnOldService(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"texts":["Hallo"]}`)) // no positions
	}))
	defer srv.Close()

	_, err := New(srv.URL).RecognizeLayout(context.Background(), [][]byte{[]byte("png")})
	if err == nil || !strings.Contains(err.Error(), "update the docifier-ocr image") {
		t.Errorf("err = %v", err)
	}
}

func TestAddTextLayerSendsThePDFAndLayout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/pdf/text-layer" {
			http.NotFound(w, r)
			return
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		pdf, _ := io.ReadAll(file)
		var layout struct {
			Pages []map[string]any `json:"pages"`
		}
		if err := json.Unmarshal([]byte(r.FormValue("layout")), &layout); err != nil {
			t.Error(err)
		}
		if len(layout.Pages) != 1 || layout.Pages[0]["page"] != float64(3) || layout.Pages[0]["width"] != float64(100) {
			t.Errorf("layout = %+v", layout)
		}
		w.Write(append(pdf, []byte(" with text")...))
	}))
	defer srv.Close()

	out, err := New(srv.URL).AddTextLayer(context.Background(), []byte("%PDF-1.4"), []LayerPage{{Index: 3, Page: Page{Width: 100, Height: 100, Lines: []Line{{Text: "x"}}}}})
	if err != nil || string(out) != "%PDF-1.4 with text" {
		t.Errorf("out = %q, err = %v", out, err)
	}
}

func TestAddTextLayerWaitsWhileServiceRestarts(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte(`{"detail":"the OCR service is restarting: 500 pages read"}`))
			return
		}
		w.Write([]byte("%PDF-1.4 with text"))
	}))
	defer srv.Close()

	out, err := quickRetries(New(srv.URL)).AddTextLayer(context.Background(), []byte("%PDF-1.4"), []LayerPage{{Index: 0}})
	if err != nil || string(out) != "%PDF-1.4 with text" {
		t.Errorf("out = %q, err = %v", out, err)
	}
	if requests != 2 {
		t.Errorf("got %d requests, want 2", requests)
	}
}

func TestAddTextLayerRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		w.Write([]byte(`{"detail":"the PDF is digitally signed"}`))
	}))
	defer srv.Close()

	_, err := New(srv.URL).AddTextLayer(context.Background(), []byte("%PDF-1.4"), nil)
	if !errors.Is(err, ErrUnsupportedPDF) || !strings.Contains(err.Error(), "digitally signed") {
		t.Errorf("err = %v", err)
	}
}
