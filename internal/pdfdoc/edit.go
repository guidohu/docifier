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

// RemovePages returns the PDF in data without the given pages (1-based).
// Pages past the end are an error, and so is removing every page.
func RemovePages(ctx context.Context, data []byte, pages []int) ([]byte, error) {
	conf := editConfig()
	n, err := api.PageCount(ctx, bytes.NewReader(data), conf)
	if err != nil {
		return nil, fmt.Errorf("read pdf: %w", err)
	}
	drop := map[int]bool{}
	for _, p := range pages {
		if p < 1 || p > n {
			return nil, fmt.Errorf("page %d of %d: %w", p, n, ErrNoSuchPage)
		}
		drop[p] = true
	}
	if len(drop) == 0 {
		return data, nil
	}
	if len(drop) >= n {
		return nil, ErrNoPagesLeft
	}
	sel := make([]string, 0, len(drop))
	for p := range drop {
		sel = append(sel, strconv.Itoa(p))
	}
	sort.Strings(sel)
	var out bytes.Buffer
	if err := api.RemovePages(ctx, bytes.NewReader(data), &out, sel, conf); err != nil {
		return nil, fmt.Errorf("remove pages: %w", err)
	}
	return out.Bytes(), nil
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
