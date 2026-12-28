package browse

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/chromedp/cdproto/network"
)

type previewTransport func(*http.Request) (*http.Response, error)

func (f previewTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPreviewResourcePolicy(t *testing.T) {
	p := previewSession{external: true, client: publicAssetClient()}
	for _, tc := range []struct {
		kind        network.ResourceType
		method, url string
	}{
		{network.ResourceTypeFetch, "GET", "https://invalid.local/resource"},
		{network.ResourceTypeImage, "POST", "https://invalid.local/resource"},
		{network.ResourceTypeScript, "GET", "http://user:pass@localhost:8080"},
		{network.ResourceTypeMedia, "GET", "file:///example"},
		{network.ResourceTypeStylesheet, "GET", "http://127.0.0.1/"},
		{network.ResourceTypeImage, "GET", "http://[::1]/"},
	} {
		if _, _, err := p.load(t.Context(), tc.kind, tc.method, tc.url); err == nil {
			t.Fatal(tc)
		}
	}
	if validAssetType(network.ResourceTypeScript, "text/html") ||
		validAssetType(network.ResourceTypeDocument, "image/png") {
		t.Fatal("mismatched response")
	}
	for i := 0; i < maxConsoleLines+4; i++ {
		p.record("error", strings.Repeat("文", 1800), "https://invalid.local/?secret", 1, 1)
	}
	state := p.status(false)
	if state["discarded"] != 4 || len(state["lines"].([]M)) != maxConsoleLines {
		t.Fatal(state["discarded"])
	}
	for _, line := range state["lines"].([]M) {
		if !utf8.ValidString(line["text"].(string)) || line["site"] != "invalid.local" {
			t.Fatal("console location or truncation")
		}
	}
	if s := p.status(true); s["errors"] != 0 || len(s["lines"].([]M)) != 0 {
		t.Fatal(s)
	}
}

func TestPreviewBroker(t *testing.T) {
	if os.Getenv("BQTRAIN_BROWSER_TEST") != "1" {
		t.Skip("opt-in Chromium")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	b := New(ctx, false)
	defer b.Close()
	var hits atomic.Int64
	b.assetClient = &http.Client{Transport: previewTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://fixture.invalid/script.js" || r.Method != "GET" || r.Header.Get("Cookie") != "" ||
			r.Header.Get("Authorization") != "" ||
			r.Header.Get("Referer") != "" {
			t.Error("unapproved request", r.URL, r.Header)
		}
		hits.Add(1)
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(strings.NewReader(`console.log('broker-result')`)),
			Header:     http.Header{"Content-Type": []string{"application/javascript"}},
		}, nil
	})}
	call := func(c Command) M {
		t.Helper()
		got, e := b.Do(ctx, c)
		if e != nil {
			t.Fatal(e)
		}
		return got
	}
	var id string
	run := func(assets bool, want string) M {
		t.Helper()
		doc, e := PreviewDocument(
			"html",
			`<script>console.warn("inline-demo")</script><script src="https://fixture.invalid/script.js"></script><script>fetch("https://fixture.invalid/disallowed").catch(()=>{});throw Error("test-error")</script>`,
			nil,
			assets,
		)
		if e != nil {
			t.Fatal(e)
		}
		action := "navigate"
		if id == "" {
			action = "open"
		}
		frame := call(
			Command{Action: action, ID: id, Preview: true, ExternalAssets: assets, HTML: doc, Width: 480, Height: 320},
		)
		id = frame["id"].(string)
		for attempts := 0; attempts < 16; attempts++ {
			status := frame["console"].(M)
			text := fmt.Sprint(status["lines"])
			if strings.Contains(text, want) && strings.Contains(text, "inline-demo") &&
				strings.Contains(text, "test-error") &&
				status["blocked"].(int) > 0 {
				return status
			}
			time.Sleep(45 * time.Millisecond)
			frame = call(Command{Action: "frame", ID: id})
		}
		t.Fatal(frame["console"])
		return nil
	}
	if state := run(false, "inline-demo"); hits.Load() != 0 || state["external"] != false ||
		strings.Contains(fmt.Sprint(state), "broker-result") {
		t.Fatal(state)
	}
	if state := run(true, "broker-result"); hits.Load() != 1 || state["errors"].(int) == 0 || state["requests"] != 1 {
		t.Fatal(state)
	}
	if state := call(Command{Action: "clear-console", ID: id})["console"].(M); state["errors"] != 0 ||
		state["blocked"] != 0 ||
		len(state["lines"].([]M)) > 0 {
		t.Fatal(state)
	}
	if state := run(false, "inline-demo"); hits.Load() != 1 || state["external"] != false ||
		strings.Contains(fmt.Sprint(state), "broker-result") {
		t.Fatal(state)
	}
}
