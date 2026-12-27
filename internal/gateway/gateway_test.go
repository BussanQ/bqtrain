package gateway

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, handler http.HandlerFunc) *Gateway {
	t.Helper()
	g, err := OpenLocal(func(w http.ResponseWriter, r *http.Request) {
		for _, key := range []string{"Authorization", "Cookie", "Origin", "X-Forwarded-For"} {
			if r.Header.Get(key) != "" {
				t.Error("unexpected request header", key)
			}
		}
		handler(w, r)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	return g
}

func TestGatewayStream(t *testing.T) {
	release := make(chan struct{})
	g := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/api/inference/chat/completions?test=1" || r.Header.Get("X-BQTrain-Events") != "1" {
			t.Error("lost SSE request parameters")
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Set-Cookie", "server=private")
		fmt.Fprint(w, "data: 初始\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-release:
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "POST", g.Base+"/api/inference/chat/completions?test=1", strings.NewReader("{}"))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-BQTrain-Events", "1")
	r.Header.Set("Origin", "wails://wails")
	r.Header.Set("Authorization", "unused")
	r.Header.Set("Cookie", "discard=1")
	r.Header.Set("X-Forwarded-For", "test")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal("no response to streamed prompt")
	}
	defer res.Body.Close()
	if res.Header.Get("Access-Control-Allow-Origin") != "wails://wails" || res.Header.Get("Set-Cookie") != "" || res.StatusCode != 200 {
		t.Error("unexpected response headers")
	}
	stream := bufio.NewReader(res.Body)
	first, err := stream.ReadString('\n')
	close(release)
	if err != nil || first != "data: 初始\n" {
		t.Fatal("the first event was not flushed")
	}
	tail, err := io.ReadAll(stream)
	if err != nil || string(tail) != "\ndata: [DONE]\n\n" {
		t.Fatal("lost final stream event")
	}
}

func TestGatewayBoundaries(t *testing.T) {
	g := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models/config//tmp/本地模型":
			fmt.Fprint(w, "ok")
		case "/api/file":
			w.Header().Set("Location", "https://example.invalid")
			w.WriteHeader(302)
		case "/api/datasets/upload":
			n, err := io.Copy(io.Discard, r.Body)
			if n != 2<<20 || err != nil {
				t.Errorf("received %d bytes instead of the entire upload", n)
			}
			w.WriteHeader(201)
		default:
			t.Error("unexpected route")
		}
	})
	for _, c := range []struct {
		method, path, origin string
		status               int
	}{
		{"OPTIONS", "/api/file", "wails://wails", 204},
		{"GET", "/api/file", "https://outside.invalid", 403},
		{"GET", "/api/file", "", 502},
		{"GET", "/api/models/config/%2Ftmp%2F本地模型", "", 200},
		{"POST", "/api/datasets/upload", "", 201},
		{"GET", "/api/.%2e/file", "", 404},
		{"GET", "/settings", "", 404},
		{"TRACE", "/api/file", "", 405},
		{"GET", "/missing-key", "", 404},
	} {
		var payload io.Reader
		if c.method == "POST" {
			payload = strings.NewReader(strings.Repeat("0", 2<<20))
		}
		target := g.Base + c.path
		if c.path == "/missing-key" {
			target = "http://" + g.host + "/api/file"
		}
		r, err := http.NewRequest(c.method, target, payload)
		if err != nil {
			t.Fatal("invalid test fixture")
		}
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Errorf("failed to access %s", c.path)
			continue
		}
		res.Body.Close()
		if res.StatusCode != c.status {
			t.Errorf("%s %s received %d, want %d", c.method, c.path, res.StatusCode, c.status)
		}
	}
}

func TestGatewayDownload(t *testing.T) {
	const value = "测试文件\n"
	remote := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.RequestURI() != "/api/download?entry=4" || r.Header.Get("Content-Type") != "application/json" || string(body) != "{}" {
			t.Error("missing request metadata")
		}
		io.WriteString(w, value)
	})
	local, err := OpenLocal(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/api/download?entry=4" {
			t.Error("wrong local route")
		}
		io.WriteString(w, value)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	for gate, body := range map[*Gateway]string{local: "", remote: "{}"} {
		res, e := gate.Download(t.Context(), "/api/download?entry=4", body)
		if e != nil {
			t.Fatal(e)
		}
		b, e := io.ReadAll(res.Body)
		res.Body.Close()
		if e != nil || string(b) != value || res.StatusCode != 200 {
			t.Fatalf("download %d %q %v", res.StatusCode, b, e)
		}
		if _, err := gate.Download(t.Context(), "https://outside.invalid/data", ""); err == nil {
			t.Fatal("accepted external download URL")
		}
	}
}
