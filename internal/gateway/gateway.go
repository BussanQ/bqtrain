// Package gateway supplies a streaming transport for webviews, independent
// of platform-specific limits on Wails custom protocol uploads and SSE.
package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"bqtrain/internal/studio"
)

type Gateway struct {
	server http.Server
	Base   string
	key    string
	host   string
	client *studio.Client
	local  func(http.ResponseWriter, *http.Request) *studio.Client
}

func Open(client *studio.Client) (*Gateway, error) {
	return open(client, nil)
}
func OpenLocal(route func(http.ResponseWriter, *http.Request) *studio.Client) (*Gateway, error) {
	return open(nil, route)
}
func open(client *studio.Client, route func(http.ResponseWriter, *http.Request) *studio.Client) (*Gateway, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	rand.Read(key)
	g := &Gateway{local: route, host: listener.Addr().String(), client: client, key: "/" + base64.RawURLEncoding.EncodeToString(key)}
	g.Base = "http://" + g.host + g.key
	g.server = http.Server{Handler: g, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 65536}
	go g.server.Serve(listener)
	return g, nil
}

func (g *Gateway) Close() {
	g.server.Close()
	if g.client != nil {
		g.client.Close()
	}
}

// The save dialog uses exactly the same route and session as the webview,
// including when the Python service is absent. Keep the capability on loopback.
func (g *Gateway) Download(ctx context.Context, path, body string) (*http.Response, error) {
	if !studio.ValidPath(path) {
		return nil, errors.New("无效的下载路径")
	}
	method := http.MethodGet
	if body != "" {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, g.Base+path, strings.NewReader(body))
	if err != nil {
		return nil, errors.New("无效的下载请求")
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	// RoundTrip has no redirect, cookie or proxy handling here. Avoid logging
	// an error containing a capability URL or a signed download token.
	transport := &http.Transport{DisableKeepAlives: true, DisableCompression: true}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return nil, errors.New("工作区下载连接中断")
	}
	return res, nil
}

const headers = "Content-Type, Accept, Range, X-Unsloth-Events, X-HF-Token, X-Unsloth-HF-Token, Last-Event-ID, X-Request-ID, X-Unsloth-Device-Id, X-Unsloth-Project-Access, X-Unsloth-Native-Path-Lease"

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != g.host || !strings.HasPrefix(r.URL.EscapedPath(), g.key+"/") {
		http.NotFound(w, r)
		return
	}
	origin := r.Header.Get("Origin")
	switch origin {
	case "", "null", "wails://wails", "wails://localhost", "http://wails.localhost", "https://wails.localhost", "http://localhost:34115", "http://127.0.0.1:5173":
	default:
		http.Error(w, "Forbidden", 403)
		return
	}
	if origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Access-Control-Expose-Headers", "Content-Range, Content-Disposition, X-Request-ID, Retry-After, Link")
	switch r.Method {
	case http.MethodOptions:
		w.Header().Set("Access-Control-Allow-Headers", headers+", X-BQ-Studio")
		w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, PATCH, DELETE")
		w.Header().Set("Access-Control-Max-Age", "300")
		w.WriteHeader(204)
		return
	case "GET", "POST", "DELETE", "PATCH", "PUT", "HEAD":
	default:
		http.Error(w, "Unsupported method", 405)
		return
	}
	path := strings.TrimPrefix(r.URL.RequestURI(), g.key)
	if !studio.ValidPath(path) {
		http.NotFound(w, r)
		return
	}
	// Forward only the headers required for the REST API. No cookies, credentials,
	// forwarding headers or loopback gateway capabilities cross this boundary.
	h := make(http.Header)
	for _, key := range strings.Split(headers, ", ") {
		for _, v := range r.Header.Values(key) {
			h.Add(key, v)
		}
	}
	explicit := r.Header.Get("X-BQ-Studio") == "1"
	r.Header = h
	r.URL, _ = url.ParseRequestURI(path)
	if r.ContentLength > 0 && r.ContentLength <= 1<<20 && strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "Request interrupted", 400)
			return
		}
		r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }
		r.Body, _ = r.GetBody()
	}
	client := g.client
	if g.local != nil {
		if explicit {
			r.Header.Set("X-BQ-Studio", "1")
		}
		client = g.local(w, r)
		r.Header.Del("X-BQ-Studio")
		if client == nil {
			return
		}
	}
	res, err := client.Do(r)
	if err != nil {
		if r.Context().Err() == nil {
			http.Error(w, "Studio 连接中断，请在运行环境中检查服务", 502)
		}
		return
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		http.Error(w, "Studio 返回意外重定向，请检查请求路径", 502)
		return
	}
	for _, key := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Content-Disposition", "X-Request-ID", "Retry-After", "Content-Encoding", "Link"} {
		if val := res.Header.Get(key); val != "" {
			w.Header().Set(key, val)
		}
	}
	w.WriteHeader(res.StatusCode)
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") || strings.Contains(res.Header.Get("Content-Type"), "ndjson") {
		ctl := http.NewResponseController(w)
		_ = ctl.Flush()
		buf := make([]byte, 32768)
		for {
			n, e := res.Body.Read(buf)
			if n > 0 {
				if _, err = w.Write(buf[:n]); err != nil {
					return
				}
				if err = ctl.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
					return
				}
			}
			if e != nil {
				return
			}
		}
	}
	_, _ = io.Copy(w, res.Body)
}
