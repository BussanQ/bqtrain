package browse

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestPublicText(t *testing.T) {
	client := publicAssetClient()
	client.Transport = previewTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.User != nil || r.URL.Fragment != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" ||
			r.Header.Get("Authorization") != "" {
			t.Fatal("leaked private metadata")
		}
		h := http.Header{}
		h.Set("Content-Type", "text/html; charset=utf-8")
		body, status := "<p>示例</p>", 200
		switch r.URL.Path {
		case "/redirect":
			status = 302
			h.Set("Location", "https://example.org/result")
			h.Set("Set-Cookie", "private=true")
		case "/plain":
			h.Set("Content-Type", "text/plain; charset=iso-8859-1")
			body = "caf\xe9"
		case "/binary":
			h.Set("Content-Type", "image/png")
		case "/large":
			body = strings.Repeat("*", pageTextLimit+1)
		case "/bad":
			body = "\xff"
		}
		return &http.Response{
			Request:       r,
			Body:          io.NopCloser(strings.NewReader(body)),
			Header:        h,
			StatusCode:    status,
			ContentLength: -1,
		}, nil
	})
	u, data, html, e := publicText(t.Context(), client, "https://example.org/redirect#ignore")
	if e != nil || !html || string(data) != "<p>示例</p>" || u.Path != "/result" {
		t.Fatal(u, string(data), html, e)
	}
	if _, data, html, e = publicText(t.Context(), client, "https://example.org/plain"); html || e != nil ||
		string(data) != "café" {
		t.Fatal(e)
	}
	for _, address := range []string{"https://example.org/binary", "https://example.org/large", "https://example.org/bad", "file:///tmp/no", "https://user@example.org/"} {
		if _, _, _, e := publicText(t.Context(), client, address); e == nil {
			t.Fatal(address)
		}
	}
	if _, _, _, e := PublicText(t.Context(), "http://127.0.0.1/"); e == nil {
		t.Fatal("private address")
	}
}
