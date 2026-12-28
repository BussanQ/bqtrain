// Package gateway supplies a streaming transport for webviews, independent
// of platform-specific limits on Wails custom protocol uploads and SSE.
package gateway

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Gateway struct {
	server http.Server
	Base   string
	key    string
	host   string
	local  http.HandlerFunc
}

func OpenLocal(route http.HandlerFunc) (*Gateway, error) {
	return OpenLocalAt(route, 0)
}

// https://fetch.spec.whatwg.org/#port-blocking
func blockedPort(port int) bool {
	switch port {
	case 1719,
		1720,
		1723,
		2049,
		3659,
		4045,
		4190,
		5060,
		5061,
		6000,
		6566,
		6665,
		6666,
		6667,
		6668,
		6669,
		6679,
		6697,
		10080:
		return true
	}
	return false
}
func CheckPort(port int) error {
	if port == 0 {
		return nil
	}
	if port < 1024 || port > 65515 || blockedPort(port) {
		return errors.New("请选择浏览器允许的 1024 至 65515 端口，或使用 0 自动分配")
	}
	return nil
}
func OpenLocalAt(route http.HandlerFunc, port int) (*Gateway, error) {
	if e := CheckPort(port); e != nil {
		return nil, e
	}
	var listener net.Listener
	var err error
	for i := 0; i <= 20; i++ {
		next := port
		if port > 0 {
			next += i
		}
		if blockedPort(next) {
			continue
		}
		listener, err = net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(next))
		if err != nil {
			if port == 0 {
				return nil, err
			}
			continue
		}
		if blockedPort(listener.Addr().(*net.TCPAddr).Port) {
			_ = listener.Close()
			listener = nil
			continue
		}
		break
	}
	if listener == nil {
		return nil, fmt.Errorf("无法分配本机端口 %d 至 %d", port, port+20)
	}
	key := make([]byte, 32)
	rand.Read(key)
	g := &Gateway{local: route, host: listener.Addr().String(), key: "/" + base64.RawURLEncoding.EncodeToString(key)}
	g.Base = "http://" + g.host + g.key
	g.server = http.Server{
		Handler:           g,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    65536,
	}
	go g.server.Serve(listener)
	return g, nil
}

func (g *Gateway) Close() {
	g.server.Close()
}

// The save dialog uses exactly the same route and session as the webview,
// including when the Python service is absent. Keep the capability on loopback.
func (g *Gateway) Download(ctx context.Context, path, body string) (*http.Response, error) {
	if !ValidPath(path) {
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

const headers = "Content-Type, Accept, Range, X-BQTrain-Events, X-HF-Token, Last-Event-ID, X-Request-ID"

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != g.host || !strings.HasPrefix(r.URL.EscapedPath(), g.key+"/") {
		http.NotFound(w, r)
		return
	}
	origin := r.Header.Get("Origin")
	switch origin {
	case "",
		"null",
		"wails://wails",
		"wails://localhost",
		"http://wails.localhost",
		"https://wails.localhost",
		"http://localhost:34115",
		"http://127.0.0.1:5173":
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
		w.Header().Set("Access-Control-Allow-Headers", headers)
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
	if !ValidPath(path) {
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
	r.Header = h
	r.URL, _ = url.ParseRequestURI(path)
	r.RequestURI = path
	g.local(&localWriter{w}, r)
}

// The application only serves data. Never let a handler redirect the webview
// or install a cookie on another loopback service.
type localWriter struct{ http.ResponseWriter }

func (w *localWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *localWriter) WriteHeader(code int) {
	w.Header().Del("Set-Cookie")
	if code >= 300 && code < 400 && code != http.StatusNotModified {
		w.Header().Del("Location")
		code = http.StatusBadGateway
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *localWriter) Write(b []byte) (int, error) {
	w.Header().Del("Set-Cookie")
	return w.ResponseWriter.Write(b)
}
func (w *localWriter) Flush() {
	w.Header().Del("Set-Cookie")
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}
