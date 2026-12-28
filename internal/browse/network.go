// Package browse runs only browsers created for this workspace. It never
// connects to an existing profile or accepts a debugging address from a client.
package browse

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ErrAddress = errors.New("仅支持不含凭据的 HTTP 或 HTTPS 网址")
var ErrPrivate = errors.New("此地址不在公网。请先明确允许该主机和端口")

func Address(raw string) (*url.URL, error) {
	if len(raw) > 8192 || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "\\\x00\r\n\t") {
		return nil, ErrAddress
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.User != nil || u.Hostname() == "" || u.Opaque != "" ||
		(u.Scheme != "http" && u.Scheme != "https") ||
		strings.Contains(u.Hostname(), "%") {
		return nil, ErrAddress
	}
	if p := u.Port(); p != "" {
		n, e := strconv.Atoi(p)
		if e != nil || n < 1 || n > 65535 {
			return nil, ErrAddress
		}
	}
	return u, nil
}

func authority(u *url.URL) string {
	port := u.Port()
	if port == "" {
		if u.Scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix(
		"192.0.2.0/24",
	), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("::/96"),
}

func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	for _, prefix := range reserved {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// Chromium sends navigations, redirects, and subresources through this
// loopback proxy. DNS is checked for every connection; the IP actually dialed
// is the same one that passed the policy. No private address is implicit.
type gate struct {
	offline   bool
	mu        sync.Mutex
	private   map[string]time.Time
	server    *http.Server
	sockets   map[net.Conn]bool
	ctx       context.Context
	stop      context.CancelFunc
	transport *http.Transport
}

func (g *gate) allow(raw string) error {
	if g.offline {
		return ErrPrivate
	}
	u, e := Address(raw)
	if e != nil {
		return e
	}
	ip, e := netip.ParseAddr(u.Hostname())
	if e != nil && u.Hostname() != "localhost" || e == nil && !ip.IsLoopback() && !ip.IsPrivate() {
		return errors.New("局域网访问请指定本机或私有 IP 地址")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.private[authority(u)] = time.Now().Add(15 * time.Minute)
	return nil
}

func (g *gate) target(ctx context.Context, addr string) (string, error) {
	if g.offline {
		return "", ErrPrivate
	}
	host, port, e := net.SplitHostPort(addr)
	if e != nil || host == "" || strings.ContainsAny(host, "\\/%@") {
		return "", ErrAddress
	}
	g.mu.Lock()
	permitted := time.Now().Before(g.private[strings.ToLower(addr)])
	g.mu.Unlock()
	if !permitted && port != "80" && port != "443" {
		return "", ErrPrivate
	}
	ctx, stop := context.WithTimeout(ctx, 6*time.Second)
	defer stop()
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if e != nil || len(ips) == 0 {
		return "", ErrAddress
	}
	picked := ips[0]
	for _, ip := range ips {
		if !public(ip) && (!permitted || !ip.IsPrivate() && !ip.IsLoopback()) {
			return "", ErrPrivate
		}
		if ip.Is4() {
			picked = ip
		}
	}
	return net.JoinHostPort(picked.String(), port), nil
}

func (g *gate) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	pinned, e := g.target(ctx, addr)
	if e != nil {
		return nil, e
	}
	return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", pinned)
}

func newGate(parent context.Context, offline bool) (*gate, error) {
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	ctx, stop := context.WithCancel(parent)
	g := &gate{ctx: ctx, stop: stop, offline: offline, private: map[string]time.Time{}, sockets: map[net.Conn]bool{}}
	g.transport = &http.Transport{
		DialContext:           g.dial,
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: 25 * time.Second,
		DisableCompression:    true,
	}
	g.server = &http.Server{
		Addr:              listener.Addr().String(),
		Handler:           g,
		ReadHeaderTimeout: 8 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    128 << 10,
	}
	go func() { _ = g.server.Serve(listener) }()
	return g, nil
}
func (g *gate) close() {
	g.stop()
	_ = g.server.Close()
	g.mu.Lock()
	defer g.mu.Unlock()
	for socket := range g.sockets {
		_ = socket.Close()
	}
}

func (g *gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if g.offline {
		http.Error(w, "Offline preview", 403)
		return
	}
	if r.Method == "CONNECT" {
		remote, e := g.dial(r.Context(), "tcp", r.Host)
		if e != nil {
			http.Error(w, "Address not available", 403)
			return
		}
		defer remote.Close()
		hj, ok := w.(http.Hijacker)
		if !ok {
			return
		}
		browser, buf, e := hj.Hijack()
		if e != nil {
			return
		}
		defer browser.Close()
		g.mu.Lock()
		if g.ctx.Err() != nil {
			g.mu.Unlock()
			return
		}
		g.sockets[browser] = true
		g.mu.Unlock()
		defer func() { g.mu.Lock(); delete(g.sockets, browser); g.mu.Unlock() }()
		_ = browser.SetDeadline(time.Now().Add(15 * time.Minute))
		if _, e = buf.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); e != nil || buf.Flush() != nil {
			return
		}
		done := make(chan struct{})
		go func() { defer close(done); _, _ = io.Copy(remote, buf.Reader); _ = remote.Close() }()
		_, _ = io.Copy(browser, remote)
		_ = browser.Close()
		<-done
		return
	}
	u, e := Address(r.URL.String())
	if e != nil || u.Scheme != "http" || r.Host != u.Host {
		http.Error(w, "Unsupported address", 403)
		return
	}
	req := r.Clone(r.Context())
	req.RequestURI = ""
	req.Header.Del("Proxy-Authorization")
	req.Header.Del("Proxy-Connection")
	req.Header.Del("Connection")
	res, e := g.transport.RoundTrip(req)
	if e != nil {
		http.Error(w, "Address not available", 403)
		return
	}
	defer res.Body.Close()
	for name, values := range res.Header {
		if !strings.EqualFold(name, "Proxy-Authenticate") {
			w.Header()[name] = values
		}
	}
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, res.Body)
}

// DialPublic resolves and connects to the same public address. Like a
// browser without a private-host grant, it rejects private DNS answers.
func DialPublic(ctx context.Context, network, addr string) (net.Conn, error) {
	return (&gate{}).dial(ctx, network, addr)
}
