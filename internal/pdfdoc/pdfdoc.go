// Package pdfdoc extracts page images and any embedded text layer from a PDF.
package pdfdoc

import (
	"fmt"

	"github.com/gen2brain/go-fitz"
)

// Page holds one rendered page of a document.
type Page struct {
	Number int
	Text   string // embedded text layer, if any (may be empty for pure scans)
	PNG    []byte
}

// Extract renders up to maxPages pages (0 = all) of the PDF at path to PNG
// images at the given DPI, along with whatever text layer is embedded.
func Extract(path string, dpi float64, maxPages int) ([]Page, error) {
	doc, err := fitz.New(path)
	if err != nil {
		return nil, fmt.Errorf("open pdf: %w", err)
	}
	defer doc.Close()

	n := doc.NumPage()
	if maxPages > 0 && n > maxPages {
		n = maxPages
	}

	pages := make([]Page, 0, n)
	for i := 0; i < n; i++ {
		text, _ := doc.Text(i) // best effort; empty for scanned pages

		png, err := doc.ImagePNG(i, dpi)
		if err != nil {
			return nil, fmt.Errorf("render page %d: %w", i, err)
		}

		pages = append(pages, Page{Number: i, Text: text, PNG: png})
	}

	return pages, nil
}

// PageCount returns the total number of pages in the PDF without rendering.
func PageCount(path string) (int, error) {
	doc, err := fitz.New(path)
	if err != nil {
		return 0, fmt.Errorf("open pdf: %w", err)
	}
	defer doc.Close()
	return doc.NumPage(), nil
}
