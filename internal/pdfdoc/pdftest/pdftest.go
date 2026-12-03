// Package pdftest builds small, valid PDFs for tests, with a correct
// cross-reference table, so both MuPDF and pdfcpu read them without repair.
package pdftest

import (
	"bytes"
	"fmt"
	"strings"
)

// Build returns an A4 PDF with one page per text: each page shows its text
// in large letters, and an empty text makes an empty (blank) page.
func Build(texts ...string) []byte {
	var objs []string
	// 1: catalog, 2: pages, 3: font; then a page and its contents per text.
	kids := make([]string, len(texts))
	for i := range texts {
		kids[i] = fmt.Sprintf("%d 0 R", 4+2*i)
	}
	objs = append(objs,
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(texts)),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	)
	for i, t := range texts {
		content := ""
		if t != "" {
			var lines []string
			// Several lines, so the page has a realistic amount of ink.
			for l := 0; l < 12; l++ {
				lines = append(lines, fmt.Sprintf("BT /F1 28 Tf 60 %d Td (%s) Tj ET", 760-l*50, escape(t)))
			}
			content = strings.Join(lines, "\n")
		}
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		)
	}

	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

func escape(s string) string {
	return strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`).Replace(s)
}
