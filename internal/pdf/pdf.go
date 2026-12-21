// Package pdf writes simple PDF documents: text in the standard Helvetica fonts, lines and
// filled rectangles on A4 pages. It is enough for reports and needs no fonts or libraries.
package pdf

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"strings"
	"time"
)

// A4 in points.
const (
	PageWidth  = 595.28
	PageHeight = 841.89
)

// Color is RGB, each 0..1.
type Color struct{ R, G, B float64 }

var (
	Black = Color{0, 0, 0}
	Gray  = Color{0.42, 0.45, 0.5}
	Light = Color{0.9, 0.91, 0.93}
)

type Doc struct {
	pages []*bytes.Buffer
	cur   *bytes.Buffer
	title string
}

func New(title string) *Doc {
	d := &Doc{title: title}
	d.AddPage()
	return d
}

// AddPage starts a new page; drawing goes there from now on.
func (d *Doc) AddPage() {
	d.cur = &bytes.Buffer{}
	d.pages = append(d.pages, d.cur)
}

// Pages is the number of pages so far.
func (d *Doc) Pages() int { return len(d.pages) }

// Text draws s with its baseline at (x, y), y measured from the top of the page.
func (d *Doc) Text(x, y, size float64, bold bool, c Color, s string) {
	font := "F1"
	if bold {
		font = "F2"
	}
	fmt.Fprintf(d.cur, "BT %.3f %.3f %.3f rg /%s %.2f Tf %.2f %.2f Td (%s) Tj ET\n", c.R, c.G, c.B, font, size, x, PageHeight-y, escape(winAnsi(s)))
}

// TextRight draws s ending at x.
func (d *Doc) TextRight(x, y, size float64, bold bool, c Color, s string) {
	d.Text(x-Width(s, size, bold), y, size, bold, c, s)
}

// Rect fills a rectangle whose top-left corner is (x, y).
func (d *Doc) Rect(x, y, w, h float64, c Color) {
	fmt.Fprintf(d.cur, "%.3f %.3f %.3f rg %.2f %.2f %.2f %.2f re f\n", c.R, c.G, c.B, x, PageHeight-y-h, w, h)
}

// Line draws a thin line from (x1, y1) to (x2, y2).
func (d *Doc) Line(x1, y1, x2, y2, width float64, c Color) {
	fmt.Fprintf(d.cur, "%.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f l S\n", c.R, c.G, c.B, width, x1, PageHeight-y1, x2, PageHeight-y2)
}

// Width is the width of s in points.
func Width(s string, size float64, bold bool) float64 {
	widths := &helvetica
	if bold {
		widths = &helveticaBold
	}
	total := 0
	for _, b := range []byte(winAnsi(s)) {
		if b >= 32 && b <= 126 {
			total += int(widths[b-32])
		} else {
			total += 556
		}
	}
	return float64(total) * size / 1000
}

// Fit shortens s with "..." so it is at most w points wide.
func Fit(s string, size float64, bold bool, w float64) string {
	if Width(s, size, bold) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && Width(string(r)+"...", size, bold) > w {
		r = r[:len(r)-1]
	}
	return string(r) + "..."
}

// WriteTo writes the finished document.
func (d *Doc) WriteTo(w io.Writer) (int64, error) {
	var out bytes.Buffer
	offsets := []int{}
	obj := func(body string) {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	n := len(d.pages)
	// 1 catalog, 2 pages, 3-4 fonts, 5 info, then a page and its content per page.
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	kids := make([]string, n)
	for i := range n {
		kids[i] = fmt.Sprintf("%d 0 R", 6+2*i)
	}
	obj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>")
	obj(fmt.Sprintf("<< /Title (%s) /Producer (KitePanel) /CreationDate (D:%s) >>", escape(winAnsi(d.title)), time.Now().UTC().Format("20060102150405Z")))
	for i, p := range d.pages {
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>", PageWidth, PageHeight, 7+2*i))
		var z bytes.Buffer
		zw := zlib.NewWriter(&z)
		_, _ = zw.Write(p.Bytes())
		_ = zw.Close()
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", len(offsets), z.Len())
		out.Write(z.Bytes())
		out.WriteString("\nendstream\nendobj\n")
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, o := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R /Info 5 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return out.WriteTo(w)
}

// winAnsi maps text to the WinAnsi (cp1252) bytes the standard fonts use; others become "?".
func winAnsi(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 32 && r <= 126, r >= 0xa0 && r <= 0xff:
			b.WriteByte(byte(r))
		case r == '\u2013':
			b.WriteByte(0x96)
		case r == '\u2014':
			b.WriteByte(0x97)
		case r == '\u2026':
			b.WriteByte(0x85)
		case r == '\u2022':
			b.WriteByte(0x95)
		case r == '\u20ac':
			b.WriteByte(0x80)
		case r == '\u2018', r == '\u2019':
			b.WriteByte('\'')
		case r == '\u201c', r == '\u201d':
			b.WriteByte('"')
		case r == '\t', r == '\n', r == '\r':
			b.WriteByte(' ')
		default:
			b.WriteByte('?')
		}
	}
	return b.String()
}

// escape protects a PDF string literal.
func escape(s string) string {
	return strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`).Replace(s)
}

// Glyph widths (1/1000 em) of the characters 32..126.
var helvetica = [95]uint16{
	278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556,
	1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556,
	333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556,
	556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584,
}

var helveticaBold = [95]uint16{
	278, 333, 474, 556, 556, 889, 722, 238, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 333, 333, 584, 584, 584, 611,
	975, 722, 722, 722, 722, 667, 611, 778, 722, 278, 556, 722, 611, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 333, 278, 333, 584, 556,
	333, 556, 611, 556, 611, 556, 333, 611, 611, 278, 278, 556, 278, 889, 611, 611,
	611, 611, 389, 556, 333, 611, 556, 778, 556, 556, 500, 389, 280, 389, 584,
}
