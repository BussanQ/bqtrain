package recognize

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"strings"
	"testing"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

func textImage(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1000, 220))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	source, e := opentype.Parse(goregular.TTF)
	if e != nil {
		t.Fatal(e)
	}
	face, e := opentype.NewFace(source, &opentype.FaceOptions{Size: 78, DPI: 72, Hinting: font.HintingFull})
	if e != nil {
		t.Fatal(e)
	}
	defer face.Close()
	pen := font.Drawer{Dst: img, Src: image.NewUniform(color.Black), Face: face, Dot: fixed.P(45, 130)}
	pen.DrawString("DOCUMENT 12345")
	var buf bytes.Buffer
	if e = jpeg.Encode(&buf, img, nil); e != nil {
		t.Fatal(e)
	}
	return buf.Bytes()
}

// Place only the JPEG on the page. There is deliberately no PDF text layer.
func scanPDF(photo []byte) []byte {
	var doc bytes.Buffer
	doc.WriteString("%PDF-1.4\n")
	paint := "q 500 0 0 110 0 0 cm /Scan Do Q"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 500 110] /Resources << /XObject << /Scan 4 0 R >> >> /Contents 5 0 R >>",
		fmt.Sprintf(
			"<< /Type /XObject /Subtype /Image /Width 1000 /Height 220 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Length %d /Filter /DCTDecode >>\nstream\n%s\nendstream",
			len(photo),
			photo,
		),
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(paint), paint),
	}
	offsets := []int{}
	for i, s := range objects {
		offsets = append(offsets, doc.Len())
		fmt.Fprintf(&doc, "%d 0 obj\n%s\nendobj\n", i+1, s)
	}
	last := doc.Len()
	fmt.Fprint(&doc, "xref\n0 6\n0000000000 65535 f \n")
	for _, pos := range offsets {
		fmt.Fprintf(&doc, "%010d 00000 n \n", pos)
	}
	fmt.Fprintf(&doc, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", last)
	return doc.Bytes()
}
func TestLocalOCR(t *testing.T) {
	info := Inspect(t.Context())
	if !info.Available {
		t.Skip("No local OCR engine")
	}
	photo := textImage(t)
	for _, pdf := range []bool{false, true} {
		if pdf && !info.PDF {
			continue
		}
		raw := photo
		if pdf {
			raw = scanPDF(photo)
		}
		result, e := Read(t.Context(), raw, Options{PDF: pdf})
		if e != nil || len(result.Pages) != 1 || !strings.Contains(result.Text, "12345") {
			t.Fatal(result, e)
		}
		b := result.Pages[0].Lines[0]
		if b.X < 0 || b.Y < 0 || b.X+b.Width > 1.0001 || b.Y+b.Height > 1.0001 || b.X > 0.16 || b.Width < 0.30 ||
			b.Height < 0.1 {
			t.Fatal(b)
		}
		t.Logf(
			"engine=%s pdf=%t text=%q x=%.3f y=%.3f confidence=%.2f",
			result.Engine,
			pdf,
			result.Text,
			b.X,
			b.Y,
			b.Confidence,
		)
	}
	if _, e := Read(t.Context(), photo, Options{Language: "/etc"}); e == nil {
		t.Fatal("language accepted")
	}
}
func TestTesseractLines(t *testing.T) {
	lines := linesTSV(
		[]byte(
			"1\t1\t0\t0\t0\t0\t0\t0\t500\t100\t-1\t\n5\t1\t1\t1\t1\t1\t10\t12\t40\t20\t90\ttwo\n5\t1\t1\t1\t1\t2\t60\t10\t70\t20\t95\twords\n",
		),
	)
	if len(lines) != 1 || lines[0].Text != "two words" || math.Abs(lines[0].Width-.24) > 1e-5 || lines[0].Y != .1 {
		t.Fatal(lines)
	}
}
