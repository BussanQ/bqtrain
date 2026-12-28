package browse

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBrowserGate(t *testing.T) {
	g, err := newGate(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer g.close()
	for _, raw := range []string{"file:///tmp/x", "http://user:password@site.org", "data:text/plain,x", "about:blank", "javascript:void(0)", "http://localhost\\@host", "https://a:70000"} {
		if _, e := Address(raw); e == nil {
			t.Fatal(raw)
		}
	}
	for _, host := range []string{"127.0.0.1:80", "[::1]:443", "[::ffff:127.0.0.1]:443", "169.254.169.254:80", "10.23.40.1:80", "100.76.3.8:80"} {
		if _, e := g.target(t.Context(), host); e == nil {
			t.Fatal(host)
		}
	}
	if err := g.allow("http://127.0.0.1:6060"); err != nil {
		t.Fatal(err)
	}
	if _, e := g.target(t.Context(), "127.0.0.1:6060"); e != nil {
		t.Fatal(e)
	}
	if _, e := g.target(t.Context(), "127.0.0.1:6061"); e == nil {
		t.Fatal("grant crossed port")
	}
	if _, e := Document("tsx", "export default (", []byte("ok")); e == nil {
		t.Fatal("invalid JSX")
	}
}

func TestPrivateChromium(t *testing.T) {
	if os.Getenv("BQTRAIN_BROWSER_TEST") != "1" {
		t.Skip("opt-in Chromium integration")
	}
	var leaked atomic.Int64
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Add(1) }))
	defer other.Close()
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		http.SetCookie(w, &http.Cookie{Name: "fixture", Value: "secret-cookie", Path: "/"})
		fmt.Fprintf(
			w,
			`<title>Local</title><style>body{margin:0}button{width:150px;height:100px}</style><button onclick="this.textContent='clicked'">tap</button><input><img src="%s/test">`,
			other.URL,
		)
	}))
	defer host.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	b := New(ctx, true)
	defer b.Close()
	if _, e := b.Do(ctx, Command{Action: "open", URL: host.URL}); e == nil {
		t.Fatal("opened private site before grant")
	}
	call := func(browser *Browser, c Command) M {
		t.Helper()
		data, e := browser.Do(ctx, c)
		if e != nil {
			t.Fatalf("%s %v", c.Action, e)
		}
		return data
	}
	call(b, Command{Action: "grant", URL: host.URL})
	info := call(b, Command{Action: "open", URL: host.URL, Width: 480, Height: 360})
	id := info["id"].(string)
	if info["title"] != "Local" || len(info["image"].([]byte)) < 100 {
		t.Fatal(info["url"], info["title"])
	}
	call(b, Command{ID: id, Action: "click", X: 50, Y: 50})
	if text := call(b, Command{ID: id, Action: "text"})["text"].(string); !strings.Contains(text, "clicked") {
		t.Fatal(text)
	}
	if site := call(b, Command{ID: id, Action: "site"}); site["cookies"] != 1 ||
		strings.Contains(fmt.Sprint(site), "secret-cookie") {
		t.Fatal(site)
	}
	call(b, Command{ID: id, Action: "clear-cookies"})
	if site := call(b, Command{ID: id, Action: "site"}); site["cookies"] != 0 {
		t.Fatal("cookies retained")
	}
	call(b, Command{ID: id, Action: "close"})
	offline := New(ctx, false)
	defer offline.Close()
	runtime, e := os.ReadFile("../../frontend/dist/assets/preview-runtime.js")
	if e != nil {
		t.Fatal(e)
	}
	source := `import React from "react"
 export default function App(){const [ok,set]=React.useState(false);return <button style={{border:0,width:220,height:200,background:ok?"#0000ff":"#ff0000"}} onClick={()=>set(true)}>demo</button>}`
	document, e := Document("tsx", source, runtime)
	if e != nil {
		t.Fatal(e)
	}
	frame := call(offline, Command{Action: "open", HTML: document, Width: 480, Height: 360})
	id = frame["id"].(string)
	readColor := func() (uint32, uint32) {
		frame = call(offline, Command{Action: "frame", ID: id})
		image, e := jpeg.Decode(bytes.NewReader(frame["image"].([]byte)))
		if e != nil {
			t.Fatal(e)
		}
		red, _, blue, _ := image.At(50, 50).RGBA()
		return red, blue
	}
	if red, blue := readColor(); red < 50000 || blue > 10000 {
		t.Fatal("React render", red, blue)
	}
	call(offline, Command{ID: id, Action: "click", X: 60, Y: 60})
	if red, blue := readColor(); blue < 50000 || red > 10000 {
		t.Fatal("React event", red, blue)
	}
	document, e = Document("html", `<img src="`+other.URL+`"><script>fetch("`+other.URL+`")</script>`, nil)
	if e != nil {
		t.Fatal(e)
	}
	call(offline, Command{Action: "navigate", ID: id, HTML: document})
	if leaked.Load() != 0 {
		t.Fatal("subresource escaped gate")
	}
}
