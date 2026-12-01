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

// Texts returns the embedded text layer of each page from (0-based) to the
// last, without rendering anything: a quick way to find the pages that have
// no text of their own.
func Texts(path string, from int) ([]string, error) {
	doc, err := fitz.New(path)
	if err != nil {
		return nil, fmt.Errorf("open pdf: %w", err)
	}
	defer doc.Close()
	var texts []string
	for i := max(from, 0); i < doc.NumPage(); i++ {
		text, _ := doc.Text(i) // best effort; empty for scanned pages
		texts = append(texts, text)
	}
	return texts, nil
}

// Render renders the given pages (0-based numbers) to PNG images at the
// given DPI, in that order.
func Render(path string, dpi float64, pages []int) ([][]byte, error) {
	doc, err := fitz.New(path)
	if err != nil {
		return nil, fmt.Errorf("open pdf: %w", err)
	}
	defer doc.Close()
	pngs := make([][]byte, 0, len(pages))
	for _, i := range pages {
		png, err := doc.ImagePNG(i, dpi)
		if err != nil {
			return nil, fmt.Errorf("render page %d: %w", i, err)
		}
		pngs = append(pngs, png)
	}
	return pngs, nil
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
