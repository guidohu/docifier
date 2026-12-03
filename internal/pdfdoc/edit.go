package pdfdoc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/gen2brain/go-fitz"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// ErrNoPagesLeft is returned when removing pages would leave none.
var ErrNoPagesLeft = errors.New("a document needs at least one page")

// editConfig is pdfcpu's configuration for every edit: stateless, so pdfcpu
// never creates a configuration folder in the home directory (which the
// container may not have, or not be allowed to write).
func editConfig() *model.Configuration {
	return model.NewStatelessConfiguration()
}

// ErrBadRotation is returned for a rotation that isn't a quarter turn or a
// multiple of one, or that leaves the pages as they are (a full turn).
var ErrBadRotation = errors.New("pages can be turned by 90, 180 or 270 degrees")

// selectPages checks that pages (1-based) are pages of the PDF in data and
// returns how many pages it has and the distinct ones, as pdfcpu selects
// them.
func selectPages(ctx context.Context, data []byte, pages []int, conf *model.Configuration) (int, []string, error) {
	n, err := api.PageCount(ctx, bytes.NewReader(data), conf)
	if err != nil {
		return 0, nil, fmt.Errorf("read pdf: %w", err)
	}
	seen := map[int]bool{}
	sel := []string{}
	for _, p := range pages {
		if p < 1 || p > n {
			return 0, nil, fmt.Errorf("page %d of %d: %w", p, n, ErrNoSuchPage)
		}
		if !seen[p] {
			seen[p] = true
			sel = append(sel, strconv.Itoa(p))
		}
	}
	sort.Strings(sel)
	return n, sel, nil
}

// RemovePages returns the PDF in data without the given pages (1-based).
// Pages past the end are an error, and so is removing every page.
func RemovePages(ctx context.Context, data []byte, pages []int) ([]byte, error) {
	conf := editConfig()
	n, sel, err := selectPages(ctx, data, pages, conf)
	if err != nil {
		return nil, err
	}
	if len(sel) == 0 {
		return data, nil
	}
	if len(sel) >= n {
		return nil, ErrNoPagesLeft
	}
	var out bytes.Buffer
	if err := api.RemovePages(ctx, bytes.NewReader(data), &out, sel, conf); err != nil {
		return nil, fmt.Errorf("remove pages: %w", err)
	}
	return out.Bytes(), nil
}

// RotatePages returns the PDF in data with the given pages (1-based) turned
// clockwise by degrees, a multiple of 90 (negative: counterclockwise). Only
// the pages' /Rotate entry changes: their content, a text layer included,
// turns with them, untouched.
func RotatePages(ctx context.Context, data []byte, pages []int, degrees int) ([]byte, error) {
	if degrees%90 != 0 || degrees%360 == 0 {
		return nil, ErrBadRotation
	}
	conf := editConfig()
	_, sel, err := selectPages(ctx, data, pages, conf)
	if err != nil {
		return nil, err
	}
	if len(sel) == 0 {
		return data, nil
	}
	var out bytes.Buffer
	if err := api.Rotate(ctx, bytes.NewReader(data), &out, degrees%360, sel, conf); err != nil {
		return nil, fmt.Errorf("rotate pages: %w", err)
	}
	return out.Bytes(), nil
}

// ErrBadSplit is returned for a split that would leave one part without
// pages.
var ErrBadSplit = errors.New("a document can only be split between two of its pages")

// Split cuts the PDF in data in two before page at (1-based): the first
// part has the pages before it, the second that page and the ones after.
// Each part needs at least one page, so at is 2 to the page count.
func Split(ctx context.Context, data []byte, at int) (first, second []byte, err error) {
	conf := editConfig()
	n, err := api.PageCount(ctx, bytes.NewReader(data), conf)
	if err != nil {
		return nil, nil, fmt.Errorf("read pdf: %w", err)
	}
	if at < 2 || at > n {
		return nil, nil, ErrBadSplit
	}
	cut := func(sel string) ([]byte, error) {
		var out bytes.Buffer
		if err := api.RemovePages(ctx, bytes.NewReader(data), &out, []string{sel}, conf); err != nil {
			return nil, fmt.Errorf("split: %w", err)
		}
		return out.Bytes(), nil
	}
	if first, err = cut(fmt.Sprintf("%d-%d", at, n)); err != nil {
		return nil, nil, err
	}
	if second, err = cut(fmt.Sprintf("1-%d", at-1)); err != nil {
		return nil, nil, err
	}
	return first, second, nil
}

// Merge joins the PDFs into one, their pages in the order given.
func Merge(ctx context.Context, docs [][]byte) ([]byte, error) {
	if len(docs) < 2 {
		return nil, errors.New("need at least two documents to combine")
	}
	rs := make([]io.ReadSeeker, len(docs))
	for i, d := range docs {
		rs[i] = bytes.NewReader(d)
	}
	var out bytes.Buffer
	if err := api.MergeRaw(ctx, rs, &out, false, editConfig()); err != nil {
		return nil, fmt.Errorf("combine: %w", err)
	}
	return out.Bytes(), nil
}

// PageInfo is what the review UI shows about one page before rendering it.
type PageInfo struct {
	// Blank says the page looks empty: no text of its own and next to no
	// ink, like the back of a single-sided letter scanned in duplex. Only a
	// hint; the user decides whether to delete it.
	Blank bool
}

// blankDPI is the resolution pages are looked at to tell whether they are
// blank: coarse enough to be quick and to smooth out scanner noise, fine
// enough that a single line of text still shows.
const blankDPI = 40

// Pages describes every page of the PDF at path.
func Pages(path string) ([]PageInfo, error) {
	doc, err := fitz.New(path)
	if err != nil {
		return nil, fmt.Errorf("open pdf: %w", err)
	}
	defer doc.Close()
	out := make([]PageInfo, doc.NumPage())
	for i := range out {
		text, _ := doc.Text(i) // best effort; empty for scanned pages
		if hasText(text) {
			continue
		}
		img, err := doc.ImageDPI(i, blankDPI)
		if err != nil {
			continue // can't tell: not blank
		}
		out[i].Blank = looksBlank(img)
	}
	return out, nil
}

// hasText says whether a page's text layer holds anything worth reading.
func hasText(s string) bool {
	n := 0
	for _, r := range s {
		if !strings.ContainsRune(" \t\r\n\f ", r) {
			n++
			if n >= 3 {
				return true
			}
		}
	}
	return false
}

// Thresholds of looksBlank. A pixel darker than inkLevel counts as ink:
// faint bleed-through from the other side of the paper stays lighter. The
// margins are left out, where hole punches, staples and the shadow of the
// paper's edge show up on a blank page too. A page with ink on less than
// inkShare of the rest is blank.
const (
	inkLevel    = 170
	marginShare = 0.08
	inkShare    = 0.0015
)

// looksBlank says whether a rendered page has (next to) no ink on it.
func looksBlank(img *image.RGBA) bool {
	b := img.Bounds()
	mx, my := int(float64(b.Dx())*marginShare), int(float64(b.Dy())*marginShare)
	inner := image.Rect(b.Min.X+mx, b.Min.Y+my, b.Max.X-mx, b.Max.Y-my)
	total := inner.Dx() * inner.Dy()
	if total <= 0 {
		return false
	}
	ink := 0
	for y := inner.Min.Y; y < inner.Max.Y; y++ {
		row := img.Pix[(y-b.Min.Y)*img.Stride:]
		for x := inner.Min.X; x < inner.Max.X; x++ {
			p := row[(x-b.Min.X)*4:]
			// Rec. 601 luma, in integers.
			if (299*int(p[0])+587*int(p[1])+114*int(p[2]))/1000 < inkLevel {
				ink++
			}
		}
	}
	return float64(ink) < inkShare*float64(total)
}
