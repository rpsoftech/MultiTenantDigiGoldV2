package invoice

import (
	"bytes"
	"fmt"
	"strings"
)

// A small PDF writer: A4 pages of fixed pitch text in Courier (a built in font, so nothing is embedded). It is enough
// for invoices and statements, which are tables of short lines, and it needs no library.

const (
	pageW, pageH = 595, 842
	margin       = 40
	lineH        = 13
	fontSize     = 9
)

type pdfDoc struct {
	pages [][]string
}

// add puts a line on the current page and starts a new page when the page is full.
func (d *pdfDoc) add(line string) {
	perPage := (pageH - 2*margin) / lineH
	if len(d.pages) == 0 || len(d.pages[len(d.pages)-1]) >= perPage {
		d.pages = append(d.pages, nil)
	}
	d.pages[len(d.pages)-1] = append(d.pages[len(d.pages)-1], line)
}

// pdfText keeps printable Latin-1 and swaps everything else for ?, then escapes the characters PDF treats as syntax.
func pdfText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\\' || r == '(' || r == ')':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r >= 32 && r < 127:
			b.WriteRune(r)
		default:
			b.WriteByte('?')
		}
	}
	return b.String()
}

// bytes renders the document. The same lines always give the same bytes.
func (d *pdfDoc) bytes() []byte {
	if len(d.pages) == 0 {
		d.pages = [][]string{nil}
	}
	var buf bytes.Buffer
	var offs []int
	obj := func(body string) {
		offs = append(offs, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", len(offs), body)
	}
	buf.WriteString("%PDF-1.4\n")
	// Object numbers: 1 catalog, 2 pages, 3 font, then a content and a page object for each page.
	kids := make([]string, len(d.pages))
	for i := range d.pages {
		kids[i] = fmt.Sprintf("%d 0 R", 5+2*i)
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(d.pages)))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Courier >>")
	for i, lines := range d.pages {
		var c strings.Builder
		fmt.Fprintf(&c, "BT /F1 %d Tf %d TL %d %d Td\n", fontSize, lineH, margin, pageH-margin)
		for _, l := range lines {
			fmt.Fprintf(&c, "(%s) '\n", pdfText(l))
		}
		c.WriteString("ET")
		content := c.String()
		obj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content))
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> >> >>", pageW, pageH, 4+2*i))
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offs)+1)
	for _, o := range offs {
		fmt.Fprintf(&buf, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offs)+1, xref)
	return buf.Bytes()
}

// Rupees writes paise as Indian grouped rupees: 1234567 paise is "12,345.67".
func Rupees(paise int64) string {
	neg := paise < 0
	if neg {
		paise = -paise
	}
	whole, frac := paise/100, paise%100
	s := fmt.Sprintf("%d", whole)
	if len(s) > 3 {
		head, tail := s[:len(s)-3], s[len(s)-3:]
		var parts []string
		for len(head) > 2 {
			parts = append([]string{head[len(head)-2:]}, parts...)
			head = head[:len(head)-2]
		}
		if head != "" {
			parts = append([]string{head}, parts...)
		}
		s = strings.Join(parts, ",") + "," + tail
	}
	out := fmt.Sprintf("%s.%02d", s, frac)
	if neg {
		out = "-" + out
	}
	return out
}

// Grams writes milligrams as grams with three decimals: 12345 mg is "12.345".
func Grams(mg int64) string {
	sign := ""
	if mg < 0 {
		sign, mg = "-", -mg
	}
	return fmt.Sprintf("%s%d.%03d", sign, mg/1000, mg%1000)
}

func rule() string { return strings.Repeat("-", 90) }

// wrap breaks text into lines of at most n characters on spaces.
func wrap(s string, n int) []string {
	var out []string
	line := ""
	for _, w := range strings.Fields(s) {
		for len(w) > n {
			if line != "" {
				out = append(out, line)
				line = ""
			}
			out, w = append(out, w[:n]), w[n:]
		}
		switch {
		case line == "":
			line = w
		case len(line)+1+len(w) <= n:
			line += " " + w
		default:
			out = append(out, line)
			line = w
		}
	}
	if line != "" {
		out = append(out, line)
	}
	return out
}
