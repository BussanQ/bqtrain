package browse

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
)

const pageTextLimit = 4 << 20

// Read a public text resource in isolation. Parsing must never load linked
// scripts, images or frames. Credentials and browser cookies are not shared.
func PublicText(ctx context.Context, address string) (*url.URL, []byte, bool, error) {
	return publicText(ctx, publicAssetClient(), address)
}
func publicText(ctx context.Context, client *http.Client, address string) (*url.URL, []byte, bool, error) {
	u, err := Address(address)
	if err != nil {
		return nil, nil, false, err
	}
	u.Fragment = ""
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return nil, nil, false, ErrAddress
	}
	req.Header.Set("Accept", "text/html,text/plain,text/markdown,application/xhtml+xml,application/json")
	response, err := client.Do(req)
	if err != nil {
		return nil, nil, false, errors.New("无法从公网读取资源")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, nil, false, errors.New("资源传输失败")
	}
	header := response.Header.Get("Content-Type")
	kind, params, e := mime.ParseMediaType(header)
	html := kind == "text/html" || kind == "application/xhtml+xml"
	if e != nil ||
		(!html && kind != "text/plain" && kind != "text/markdown" && kind != "application/json" && kind != "text/csv") {
		return nil, nil, false, errors.New("仅支持读取 HTML、纯文本、Markdown、CSV 和 JSON 网页")
	}
	oversized := errors.New("网页内容超过 4 MiB")
	if response.ContentLength > pageTextLimit {
		return nil, nil, false, oversized
	}
	raw, e := io.ReadAll(io.LimitReader(response.Body, pageTextLimit+1))
	if len(raw) > pageTextLimit {
		return nil, nil, false, oversized
	}
	if e != nil || response.ContentLength >= 0 && response.ContentLength != int64(len(raw)) {
		return nil, nil, false, errors.New("资源传输失败")
	}
	if encoding := params["charset"]; encoding != "" && !strings.EqualFold(encoding, "utf-8") {
		reader, err := charset.NewReaderLabel(encoding, bytes.NewReader(raw))
		if err != nil {
			return nil, nil, false, errors.New("网页字符编码不受支持")
		}
		raw, e = io.ReadAll(io.LimitReader(reader, pageTextLimit+1))
	}
	if len(raw) > pageTextLimit {
		return nil, nil, false, oversized
	}
	if e != nil || !utf8.Valid(raw) {
		return nil, nil, false, errors.New("网页内容不完整或编码不正确")
	}
	final := *response.Request.URL
	final.Fragment = ""
	return &final, raw, html, nil
}
