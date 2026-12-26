package native

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func officeFixture(t *testing.T, entries ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	writer := zip.NewWriter(&b)
	for i := 0; i < len(entries); i += 2 {
		f, err := writer.Create(entries[i])
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(entries[i+1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func textPDFFixture() []byte {
	var b bytes.Buffer
	fmt.Fprintln(&b, "%PDF-1.4")
	const text = "BT /F1 12 Tf 25 40 Td (Local PDF source) Tj ET"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 250 125] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(text), text),
	}
	var refs strings.Builder
	for i, body := range objects {
		fmt.Fprintf(&refs, "%010d 00000 n \n", b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	offset := b.Len()
	fmt.Fprintf(&b, "xref\n0 6\n0000000000 65535 f \n%strailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", refs.String(), offset)
	return b.Bytes()
}

func TestWorkspaceDocumentReaders(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"demo.md", []byte("\ufeff第一段\r\n第二段"), "第一段 第二段"},
		{"page.html", []byte("<title>hidden</title><script>ignored</script><p>A &amp; B</p><div>正文</div>"), "A & B 正文"},
		{"letter.eml", []byte("Content-Type: multipart/mixed; boundary=q\r\n\r\n--q\r\nContent-Type: text/plain\r\nContent-Transfer-Encoding: base64\r\n\r\nSGVsbG8=\r\n--q\r\nContent-Disposition: Attachment; filename=hidden.txt\r\nContent-Type: text/plain\r\n\r\nhidden\r\n--q--\r\n"), "Hello"},
		{"word.docx", officeFixture(t, "word/document.xml", "<w:document><w:p><w:t>本机</w:t><w:t>文档</w:t></w:p></w:document>", "word/vbaProject.bin", "hidden"), "本机文档"},
		{"slides.pptx", officeFixture(t, "ppt/slides/slide1.xml", "<p:sld><a:p><a:t>一页</a:t></a:p></p:sld>", "ppt/slides/slide2.xml", "<p:sld><a:p><a:t>二页</a:t></a:p></p:sld>"), "一页 二页"},
		{"data.xlsx", officeFixture(t, "xl/worksheets/sheet1.xml", "<sheetData><row><c t=\"s\"><v>0</v></c><c><v>72</v></c></row></sheetData>", "xl/sharedStrings.xml", "<sst><si><r><t>列</t></r><r><t>名</t></r></si></sst>"), "列名 72"},
		{"text.odt", officeFixture(t, "content.xml", "<office:body><text:p>文段<text:span>一</text:span></text:p></office:body>"), "文段一"},
		{"book.epub", officeFixture(t, "EPUB/chapter.xhtml", "<html><p>电子书</p></html>"), "电子书"},
		{"sample.pdf", textPDFFixture(), "Local PDF source"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, err := extractDocumentText(t.Context(), c.name, c.raw)
			if err != nil || strings.Join(strings.Fields(s), " ") != c.want {
				t.Fatalf("got %q, error %v", s, err)
			}
		})
	}
	for _, name := range []string{"bad.txt", "bad.pdf", "bad.xlsx", "bad.bin"} {
		if _, err := extractDocumentText(t.Context(), name, []byte{0, 0xff, 1}); err == nil {
			t.Error("accepted", name)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := extractDocumentText(ctx, "cancel.pdf", textPDFFixture()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
