package native

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
	"golang.org/x/net/html"
)

const documentFileLimit = 32 << 20
const documentTextLimit = 16 << 20

var documentTooLarge = errors.New("文档内容超出限制，请分批导入")
var documentUnreadable = errors.New("未提取到正文，请使用带文字层的文档或 UTF-8 文本")

const textFormats = ".txt .md .markdown .csv .tsv .json .jsonl .xml .log .rst .yaml .yml .toml .tex .srt .vtt"
const officeFormats = ".docx .docm .dotx .dotm .pptx .pptm .ppsx .ppsm .potx .potm .xlsx .xlsm .xltx .xltm .odt .ods .odp .ott .ots .otp .epub"

func documentExtension(name string) bool {
	return slices.Contains(strings.Fields(textFormats+" "+officeFormats+" .html .htm .xhtml .xht .pdf .fb2 .eml .mht .mhtml"), strings.ToLower(filepath.Ext(name)))
}

// All parsers operate on bounded in-memory content. No links are followed,
// Office macros executed, or ZIP members extracted onto the filesystem.
func extractDocumentText(ctx context.Context, name string, raw []byte) (text string, err error) {
	if len(raw) > documentFileLimit {
		return "", documentTooLarge
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	defer func() {
		if recover() != nil {
			text = ""
			err = documentUnreadable
		}
	}()
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".pdf":
		doc, e := pdf.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if e != nil {
			return "", documentUnreadable
		}
		pages := doc.NumPage()
		if pages > 2000 {
			return "", documentTooLarge
		}
		var b strings.Builder
		for i := 1; i <= pages; i++ {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			page, e := doc.Page(i).GetPlainText(nil)
			if e != nil {
				return "", documentUnreadable
			}
			if b.Len()+len(page) > documentTextLimit {
				return "", documentTooLarge
			}
			b.WriteString(page)
			b.WriteByte('\n')
		}
		text = b.String()
	case ".html", ".htm", ".xhtml", ".xht", ".fb2":
		text, err = documentHTML(ctx, raw)
	case ".eml", ".mht", ".mhtml":
		msg, e := mail.ReadMessage(bytes.NewReader(raw))
		if e != nil {
			return "", documentUnreadable
		}
		text, err = documentMessage(ctx, msg.Header.Get("Content-Type"), msg.Header.Get("Content-Transfer-Encoding"), msg.Body, 0)
	default:
		if slices.Contains(strings.Fields(officeFormats), ext) {
			text, err = documentOffice(ctx, ext, raw)
		} else if slices.Contains(strings.Fields(textFormats), ext) {
			text = string(raw)
		} else {
			return "", errors.New("不支持此文档格式，请转换为 TXT、Markdown、DOCX 或 PDF")
		}
	}
	if err != nil {
		return "", err
	}
	if len(text) > documentTextLimit {
		return "", documentTooLarge
	}
	text = strings.TrimSpace(strings.TrimPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "\ufeff"))
	if text == "" || strings.ContainsRune(text, 0) || !utf8.ValidString(text) {
		return "", documentUnreadable
	}
	return text, nil
}

func documentHTML(ctx context.Context, raw []byte) (string, error) {
	z := html.NewTokenizer(bytes.NewReader(raw))
	var b strings.Builder
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		kind := z.Next()
		switch kind {
		case html.ErrorToken:
			if z.Err() != io.EOF {
				return "", documentUnreadable
			}
			return b.String(), nil
		case html.StartTagToken, html.EndTagToken:
			key, _ := z.TagName()
			switch string(key) {
			case "script", "style", "title":
				if kind == html.StartTagToken {
					z.Next()
				}
			case "p", "br", "li", "div", "tr", "h1", "h2", "h3", "h4", "section":
				b.WriteByte('\n')
			}
		case html.TextToken:
			b.Write(z.Text())
		}
		if b.Len() > documentTextLimit {
			return "", documentTooLarge
		}
	}
}

func documentMessage(ctx context.Context, contentType, transfer string, r io.Reader, depth int) (string, error) {
	if depth > 8 || ctx.Err() != nil {
		return "", documentUnreadable
	}
	main, params, _ := mime.ParseMediaType(contentType)
	if strings.HasPrefix(main, "multipart/") {
		parts := multipart.NewReader(r, params["boundary"])
		var out strings.Builder
		for {
			part, err := parts.NextRawPart()
			if err == io.EOF {
				return out.String(), nil
			}
			if err != nil {
				return "", documentUnreadable
			}
			disposition, _, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
			if !strings.EqualFold(disposition, "attachment") {
				value, err := documentMessage(ctx, part.Header.Get("Content-Type"), part.Header.Get("Content-Transfer-Encoding"), part, depth+1)
				if err != nil {
					return "", err
				}
				if len(value)+out.Len() > documentTextLimit {
					return "", documentTooLarge
				}
				if main == "multipart/alternative" && value != "" {
					return value, nil
				}
				out.WriteString(value)
				out.WriteByte('\n')
			}
			part.Close()
		}
	}
	if main != "" && main != "text/plain" && main != "text/html" {
		return "", nil
	}
	switch strings.ToLower(transfer) {
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, r)
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	}
	data, err := io.ReadAll(io.LimitReader(r, documentTextLimit+1))
	if err != nil {
		return "", documentUnreadable
	}
	if main == "text/html" {
		return documentHTML(ctx, data)
	}
	return string(data), nil
}

func documentOffice(ctx context.Context, ext string, data []byte) (string, error) {
	arc, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", documentUnreadable
	}
	var b strings.Builder
	var shared []string
	var budget uint64 = 64 << 20
	// A workbook's shared string table may physically follow its sheets.
	for _, f := range arc.File {
		if f.Name == "xl/sharedStrings.xml" {
			if f.UncompressedSize64 > documentTextLimit {
				return "", documentTooLarge
			}
			src, e := f.Open()
			if e != nil {
				return "", e
			}
			dec := xml.NewDecoder(io.LimitReader(src, documentTextLimit))
			for {
				tok, e := dec.Token()
				if e == io.EOF {
					break
				}
				if e != nil || len(shared) > 500000 || ctx.Err() != nil {
					src.Close()
					return "", documentUnreadable
				}
				if t, ok := tok.(xml.StartElement); ok && t.Name.Local == "si" {
					var elem struct {
						Text string   `xml:"t"`
						Runs []string `xml:"r>t"`
					}
					if e = dec.DecodeElement(&elem, &t); e != nil {
						src.Close()
						return "", e
					}
					shared = append(shared, elem.Text+strings.Join(elem.Runs, ""))
				}
			}
			src.Close()
			break
		}
	}
	for _, f := range arc.File {
		name := f.Name
		ebook := ext == ".epub" && (strings.HasSuffix(name, ".xhtml") || strings.HasSuffix(name, ".html") || strings.HasSuffix(name, ".htm"))
		sheet := strings.HasPrefix(name, "xl/worksheets/sheet") && strings.HasSuffix(name, ".xml")
		slide := strings.HasPrefix(name, "ppt/slides/slide") && strings.HasSuffix(name, ".xml")
		if name != "word/document.xml" && name != "content.xml" && !ebook && !sheet && !slide {
			continue
		}
		if f.UncompressedSize64 > budget {
			return "", documentTooLarge
		}
		budget -= f.UncompressedSize64
		src, e := f.Open()
		if e != nil {
			return "", e
		}
		raw, e := io.ReadAll(io.LimitReader(src, int64(f.UncompressedSize64)+1))
		src.Close()
		if e != nil {
			return "", documentUnreadable
		}
		if ebook {
			text, e := documentHTML(ctx, raw)
			if e != nil {
				return "", e
			}
			b.WriteString(text)
		} else if e := documentXML(ctx, &b, raw, shared, sheet, name == "content.xml"); e != nil {
			return "", e
		}
		b.WriteByte('\n')
		if b.Len() > documentTextLimit {
			return "", documentTooLarge
		}
	}
	return b.String(), nil
}

func documentXML(ctx context.Context, b *strings.Builder, raw []byte, shared []string, sheet, openDoc bool) error {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	textDepth := 0
	sharedCell := false
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if b.Len() > documentTextLimit {
			return documentTooLarge
		}
		tok, e := dec.Token()
		if e == io.EOF {
			return nil
		}
		if e != nil {
			return documentUnreadable
		}
		switch t := tok.(type) {
		case xml.StartElement:
			key := t.Name.Local
			if key == "t" || openDoc && (key == "p" || key == "h") {
				textDepth++
			}
			if sheet && key == "c" {
				sharedCell = false
				for _, attr := range t.Attr {
					if attr.Name.Local == "t" && attr.Value == "s" {
						sharedCell = true
					}
				}
			}
			if sheet && key == "v" {
				var value string
				if e = dec.DecodeElement(&value, &t); e != nil {
					return e
				}
				if sharedCell {
					idx, e := strconv.Atoi(value)
					if e != nil || idx < 0 || idx >= len(shared) {
						return documentUnreadable
					}
					value = shared[idx]
				}
				b.WriteString(value)
			}
			if key == "tab" {
				b.WriteByte('\t')
			}
			if key == "br" {
				b.WriteByte('\n')
			}
		case xml.CharData:
			if textDepth > 0 {
				b.Write(t)
			}
		case xml.EndElement:
			key := t.Name.Local
			if key == "t" || openDoc && (key == "p" || key == "h") {
				textDepth--
			}
			if key == "p" || openDoc && key == "h" || sheet && key == "row" {
				b.WriteByte('\n')
			}
			if sheet && key == "c" {
				b.WriteByte('\t')
			}
		}
	}
}
