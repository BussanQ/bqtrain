package native

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf16"

	"golang.org/x/net/html"
)

// Render only the textual content of sanitized chat markup. In particular,
// embedded images, links and styles never make the exporter fetch a URL.
func exportChatPDF(w http.ResponseWriter, m M) (any, error) {
	raw := str(m, "html")
	if len(raw) == 0 || len(raw) > 8<<20 {
		return nil, errors.New("聊天内容为空或过长，请分段导出")
	}
	text := strings.Builder{}
	text.WriteString(str(m, "title") + "\n" + str(m, "model") + "\n\n")
	scan := html.NewTokenizer(strings.NewReader(raw))
	for {
		k := scan.Next()
		if k == html.ErrorToken {
			if e := scan.Err(); e != io.EOF {
				return nil, e
			}
			break
		}
		switch k {
		case html.TextToken:
			text.Write(scan.Text())
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			name, _ := scan.TagName()
			switch string(name) {
			case "p", "div", "pre", "li", "tr", "h1", "h2", "h3", "h4":
				if k == html.EndTagToken {
					text.WriteByte('\n')
				}
			case "br", "hr":
				text.WriteByte('\n')
			case "td", "th":
				if k == html.EndTagToken {
					text.WriteString("   ")
				}
			}
		}
	}
	lines := []string{}
	for _, line := range strings.Split(text.String(), "\n") {
		start, width := 0, 0
		for i, r := range line {
			n := 2
			if r < 128 {
				n = 1
			}
			if width+n > 84 {
				lines = append(lines, line[start:i])
				start = i
				width = 0
			}
			width += n
		}
		lines = append(lines, line[start:])
	}
	// Use the standard PDF Simplified Chinese CID font and Unicode CMap.
	const pageSize = 42
	n := (len(lines) + pageSize - 1) / pageSize
	if n > 2000 {
		return nil, errors.New("页数过多，请分段导出")
	}
	var pdf bytes.Buffer
	offsets := []int{0}
	pdf.WriteString("%PDF-1.5\n")
	object := func(body string) {
		offsets = append(offsets, pdf.Len())
		fmt.Fprintf(&pdf, "%d 0 obj\n%s\nendobj\n", len(offsets)-1, body)
	}
	object("<< /Type /Catalog /Pages 2 0 R >>")
	pages := strings.Builder{}
	for i := range n {
		fmt.Fprintf(&pages, "%d 0 R ", 5+i*2)
	}
	object(fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", n, pages.String()))
	object("<< /Type /Font /Subtype /Type0 /BaseFont /STSong-Light /Encoding /UniGB-UTF16-H /DescendantFonts [4 0 R] >>")
	object(
		"<< /Type /Font /Subtype /CIDFontType0 /BaseFont /STSong-Light /CIDSystemInfo << /Registry (Adobe) /Ordering (GB1) /Supplement 5 >> >>",
	)
	for i := range n {
		object(
			fmt.Sprintf(
				"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>",
				6+i*2,
			),
		)
		var body bytes.Buffer
		body.WriteString("BT /F1 11 Tf 18 TL 46 792 Td\n")
		for _, line := range lines[i*pageSize : min(len(lines), (i+1)*pageSize)] {
			b := make([]byte, 0, len(line)*2)
			for _, ch := range utf16.Encode([]rune(line)) {
				b = binary.BigEndian.AppendUint16(b, ch)
			}
			fmt.Fprintf(&body, "<%X> Tj T*\n", b)
		}
		body.WriteString("ET\n")
		object(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", body.Len(), body.String()))
	}
	pos := pdf.Len()
	fmt.Fprintf(&pdf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets))
	for _, offset := range offsets[1:] {
		fmt.Fprintf(&pdf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&pdf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets), pos)
	w.Header().Set("Content-Type", "application/pdf")
	_, _ = w.Write(pdf.Bytes())
	return nil, sent
}
