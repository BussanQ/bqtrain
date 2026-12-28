package browse

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestPublicLinkDownload(t *testing.T) {
	c := publicAssetClient()
	seen := 0
	c.Transport = previewTransport(func(r *http.Request) (*http.Response, error) {
		seen++
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" ||
			r.URL.Fragment != "" {
			t.Fatal("private request metadata forwarded")
		}
		result := &http.Response{
			StatusCode:    200,
			Header:        http.Header{},
			Body:          io.NopCloser(strings.NewReader("demo")),
			ContentLength: -1,
			Request:       r,
		}
		switch r.URL.Path {
		case "/redirect":
			result.StatusCode = 302
			result.Header.Set("Location", "https://example.org/final")
			result.Header.Set("Set-Cookie", "private=true")
		case "/downgrade":
			result.StatusCode = 302
			result.Header.Set("Location", "http://example.org/")
		case "/partial":
			result.ContentLength = 9
		}
		return result, nil
	})
	for _, address := range []string{"file:///tmp/test", "https://name:password@example.org", "http://invalid\n/path"} {
		if _, e := downloadLink(t.Context(), c, address, io.Discard, 32); e == nil || seen != 0 {
			t.Fatal("invalid address sent")
		}
	}
	var buf bytes.Buffer
	if n, e := downloadLink(t.Context(), c, "https://example.org/redirect#private", &buf, 4); e != nil || n != 4 ||
		seen != 2 ||
		buf.String() != "demo" {
		t.Fatal(e, n, seen)
	}
	for path, maxSize := range map[string]int64{"partial": 32, "large": 2, "downgrade": 32} {
		if _, e := downloadLink(t.Context(), c, "https://example.org/"+path, io.Discard, maxSize); e == nil {
			t.Fatal(path)
		}
	}
	if _, e := DownloadLink(t.Context(), "http://127.0.0.1:1/secret?key=secret", io.Discard); e == nil ||
		strings.Contains(e.Error(), "secret") {
		t.Fatal(e)
	}
}
