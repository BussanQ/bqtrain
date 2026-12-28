package workbench

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"bqtrain/internal/gateway"
	"bqtrain/internal/hostenv"
	"bqtrain/internal/native"
)

type Options struct {
	Listen     string `json:"listen"`
	PublicURL  string `json:"publicURL,omitempty"`
	Cert       string `json:"cert,omitempty"`
	Key        string `json:"key,omitempty"`
	AllowHTTP  bool   `json:"allowHTTP,omitempty"`
	AllowTools bool   `json:"allowTools,omitempty"`
	AutoStart  bool   `json:"autoStart"`
}

func (o Options) validate() (net.IP, error) {
	host, port, e := net.SplitHostPort(o.Listen)
	ip := net.ParseIP(host)
	number, err := strconv.Atoi(port)
	if e != nil || ip == nil || err != nil || number < 0 || number > 65535 ||
		!(ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified()) {
		return nil, errors.New("请输入回环或局域网 IP 与端口，例如 127.0.0.1:8110")
	}
	if (o.Cert == "") != (o.Key == "") {
		return nil, errors.New("需要同时指定 TLS 证书与私钥")
	}
	if !ip.IsLoopback() && o.Cert == "" && !o.AllowHTTP {
		return nil, errors.New("局域网监听需要 TLS 证书，或显式允许明文 HTTP")
	}
	if o.PublicURL != "" {
		u, err := url.Parse(o.PublicURL)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" || u.String() != "https://"+u.Host {
			return nil, errors.New("公开地址需为 HTTPS 源，不能含路径")
		}
	}
	return ip, nil
}

func (b *Workbench) AutoStart() error {
	if err := b.autoTunnel(); err != nil {
		b.log("临时链接启动失败: " + err.Error())
	}
	data, err := os.ReadFile(filepath.Join(b.root, "web.json"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var opts Options
	if err = json.Unmarshal(data, &opts); err != nil {
		return err
	}
	if opts.AutoStart {
		_, err = b.Listen(opts)
	}
	return err
}

func (b *Workbench) Listen(opts Options) (string, error) {
	ip, err := opts.validate()
	if err != nil {
		return "", err
	}
	var cert tls.Certificate
	if opts.Cert != "" {
		if cert, err = tls.LoadX509KeyPair(opts.Cert, opts.Key); err != nil {
			return "", fmt.Errorf("无法加载 TLS 证书与私钥: %w", err)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.server != nil {
		return "", errors.New("请先关闭当前网页服务")
	}
	network := "tcp4"
	if ip.To4() == nil {
		network = "tcp6"
	}
	ln, err := net.Listen(network, opts.Listen)
	if err != nil {
		return "", err
	}
	scheme := "http"
	if opts.Cert != "" {
		scheme = "https"
		ln = tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	}
	addr := ln.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	url := scheme + "://" + addr
	if ip.IsUnspecified() {
		host := "127.0.0.1"
		if network == "tcp6" {
			host = "::1"
		}
		url = scheme + "://" + net.JoinHostPort(host, port)
	}
	if opts.PublicURL != "" {
		url = opts.PublicURL
	}
	server := &http.Server{
		Addr:              addr,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    65536,
		BaseContext:       func(net.Listener) context.Context { return b.ctx },
	}
	name := "bqtrain_" + port + "_" + secret()[:10]
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		local, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		allowed := r.Host == addr || local != nil && r.Host == local.String() ||
			(ip.IsLoopback() || ip.IsUnspecified()) && r.Host == "localhost:"+port
		peer, _, _ := net.SplitHostPort(r.RemoteAddr)
		remote := !net.ParseIP(peer).IsLoopback()
		actual := scheme + "://" + r.Host
		if opts.PublicURL != "" && r.Host == strings.TrimPrefix(opts.PublicURL, "https://") {
			actual = opts.PublicURL
			allowed = true
			remote = true
		}
		if !allowed || r.URL.IsAbs() || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != actual) {
			http.Error(w, "Forbidden", 403)
			return
		}
		b.mu.Lock()
		if b.server != server || b.closed {
			b.mu.Unlock()
			http.Error(w, "Unavailable", 503)
			return
		}
		b.workers.Add(1)
		b.mu.Unlock()
		defer b.workers.Done()
		secure := strings.HasPrefix(actual, "https://")
		cookie := name
		if remote {
			cookie += "_remote"
		}
		if secure {
			cookie = "__Host-" + cookie
		}
		cfg := webAccess{secure: secure, limited: remote && !opts.AllowTools, remote: remote}
		b.browser(w, r.WithContext(context.WithValue(r.Context(), accessKey{}, cfg)), cookie)
	})
	b.server, b.endpoint, b.options = server, url, opts
	b.listenerID = name
	b.workers.Add(1)
	go func() {
		defer b.workers.Done()
		if e := server.Serve(ln); e != nil && !errors.Is(e, http.ErrServerClosed) {
			b.log("网页服务已中断: " + e.Error())
			b.mu.Lock()
			if b.server == server {
				b.server = nil
				b.endpoint = ""
			}
			b.mu.Unlock()
		}
	}()
	return url, nil
}

func (b *Workbench) StopWeb() {
	b.mu.Lock()
	srv := b.server
	name := b.listenerID
	b.server = nil
	b.endpoint = ""
	b.mu.Unlock()
	for _, suffix := range []string{"", "_remote"} {
		b.sessions.revokeListener(name + suffix)
		b.sessions.revokeListener("__Host-" + name + suffix)
	}
	if srv != nil {
		_ = srv.Close()
	}
}

func (b *Workbench) webSettings(w http.ResponseWriter, r *http.Request, desktop bool) {
	if r.Method == "GET" {
		b.mu.Lock()
		endpoint, opts := b.endpoint, b.options
		b.mu.Unlock()
		if opts.Listen == "" {
			if data, err := os.ReadFile(filepath.Join(b.root, "web.json")); err == nil {
				_ = json.Unmarshal(data, &opts)
			}
			if opts.Listen == "" {
				opts.Listen = "127.0.0.1:8110"
			}
		}
		reply(w, 200, M{"endpoint": endpoint, "config": opts, "editable": desktop, "addresses": localIPs()})
		return
	}
	if !desktop {
		fail(w, 403, errors.New("仅本机桌面可更改网页监听配置"))
		return
	}
	if r.Method == "DELETE" {
		if e := os.Remove(filepath.Join(b.root, "web.json")); e != nil && !os.IsNotExist(e) {
			fail(w, 400, e)
			return
		}
		b.StopWeb()
		b.mu.Lock()
		b.options.AutoStart = false
		b.mu.Unlock()
		reply(w, 200, M{"stopped": true})
		return
	}
	if r.Method != "POST" {
		http.NotFound(w, r)
		return
	}
	var opts Options
	if e := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&opts); e != nil {
		fail(w, 400, e)
		return
	}
	endpoint, e := b.Listen(opts)
	if e != nil {
		fail(w, 400, e)
		return
	}
	data, _ := json.Marshal(opts)
	if e = hostenv.WritePrivate(filepath.Join(b.root, "web.json"), data); e != nil {
		b.StopWeb()
		fail(w, 400, e)
		return
	}
	reply(w, 200, M{"endpoint": endpoint})
}

func localIPs() []string {
	result := []string{"127.0.0.1"}
	if addrs, e := net.InterfaceAddrs(); e == nil {
		for _, addr := range addrs {
			if ip, _, err := net.ParseCIDR(addr.String()); err == nil && ip.IsPrivate() {
				result = append(result, ip.String())
			}
		}
	}
	return result
}

func (b *Workbench) browser(w http.ResponseWriter, r *http.Request, cookie string) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	if token, ok := strings.CutPrefix(r.URL.Path, "/preview/"); ok {
		if b.Owner.OwnerActive() {
			b.Owner.ServePreview(w, r, token)
		} else {
			http.NotFound(w, r)
		}
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/v1/") {
		if r.Method != "GET" && r.Method != "HEAD" {
			http.NotFound(w, r)
			return
		}
		h.Set(
			"Content-Security-Policy",
			"default-src 'self'; img-src 'self' data: blob: https:; media-src 'self' data: blob:; font-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'wasm-unsafe-eval'; frame-src 'self' blob:; worker-src blob: 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'",
		)
		if !strings.HasPrefix(r.URL.Path, "/assets/") && !strings.Contains(r.URL.Path, ".") {
			r.URL.Path = "/"
		}
		http.FileServerFS(b.assets).ServeHTTP(w, r)
		return
	}
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; sandbox")
	if !gateway.ValidPath(r.URL.RequestURI()) {
		http.NotFound(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/") &&
		(len(r.Header.Values("Authorization")) > 0 || len(r.Header.Values("X-Api-Key")) > 0) {
		b.Owner.ServeWebAPI(w, r)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("Origin") == "" ||
		r.Header.Get("Sec-Fetch-Site") == "cross-site" ||
		r.Header.Get("Sec-Fetch-Site") == "same-site" {
		fail(w, 403, errors.New("仅允许同源请求"))
		return
	}
	if !b.Owner.OwnerActive() {
		fail(w, 401, ErrOwner)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/session/") && r.URL.Path != "/api/session/state" {
		b.auth(w, r, cookie)
		return
	}
	session, ok := b.sessions.find(r, cookie)
	if !ok {
		fail(w, 401, errAuth)
		return
	}
	a, e := b.Owner.ResolveLogin(session.id, session.version)
	if e != nil {
		b.sessions.logout(w, r, cookie)
		fail(w, 401, errAuth)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(session.ctx, cancel)
	defer stop()
	defer cancel()
	req := native.WithLoginLifetime(r.WithContext(ctx), session.ctx)
	req.Header = make(http.Header)
	for _, key := range []string{"Content-Type", "Accept", "Range", "X-BQTrain-Events", "X-HF-Token", "Last-Event-ID", "X-Request-ID"} {
		for _, value := range r.Header.Values(key) {
			req.Header.Add(key, value)
		}
	}
	b.dispatch(w, req, a, false)
}
