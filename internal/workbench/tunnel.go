package workbench

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"bqtrain/internal/hostenv"
)

type tunnelConfig struct {
	AutoStart  bool `json:"autoStart"`
	AllowTools bool `json:"allowTools"`
}

type tunnel struct {
	config                 tunnelConfig
	state, origin, problem string
	cancel                 context.CancelFunc
	srv                    *http.Server
	cookie                 string
}

type webAccess struct{ secure, limited, remote bool }
type accessKey struct{}

func access(r *http.Request) webAccess { v, _ := r.Context().Value(accessKey{}).(webAccess); return v }

var quickOrigin = regexp.MustCompile(`https://[a-z0-9]+(?:-[a-z0-9]+)*\.trycloudflare\.com(?:[ /]|$)`)

func (b *Workbench) autoTunnel() error {
	raw, e := os.ReadFile(filepath.Join(b.root, "remote.json"))
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	var cfg tunnelConfig
	if e = json.Unmarshal(raw, &cfg); e != nil {
		return e
	}
	if !cfg.AutoStart {
		return nil
	}
	return b.openTunnel(cfg)
}

func (b *Workbench) openTunnel(cfg tunnelConfig) error {
	ready, e := b.Owner.LoginEnabled("owner")
	if e != nil || !ready {
		return errors.New("请先登录网页端并完成属主密码设置")
	}
	path, e := exec.LookPath("cloudflared")
	if e != nil {
		return errors.New("请先安装 cloudflared，并将其加入 BQTrain 的 PATH")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.tunnel != nil && b.tunnel.state != "failed" {
		return errors.New("隧道已在运行或工作台已关闭")
	}
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(b.ctx)
	t := &tunnel{config: cfg, state: "starting", cancel: cancel, cookie: "__Host-bqtrain_" + secret()[:16]}
	t.srv = &http.Server{ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 65536,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	t.srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		if b.closed || b.tunnel != t || t.state != "running" || r.URL.IsAbs() || t.origin != "https://"+r.Host ||
			r.Header.Get("Origin") != "" && r.Header.Get("Origin") != t.origin {
			b.mu.Unlock()
			http.Error(w, "Forbidden", 403)
			return
		}
		b.workers.Add(1)
		policy := webAccess{secure: true, remote: true, limited: !t.config.AllowTools}
		b.mu.Unlock()
		defer b.workers.Done()
		b.browser(w, r.WithContext(context.WithValue(r.Context(), accessKey{}, policy)), t.cookie)
	})
	cmd := exec.CommandContext(ctx, path, "tunnel", "--no-autoupdate", "--url", "http://"+ln.Addr().String())
	cmd.WaitDelay = 3 * time.Second
	// Do not pass Hub credentials, API keys, or an existing tunnel token.
	for _, name := range []string{"PATH", "HOME", "USERPROFILE", "SYSTEMROOT", "TMP", "TEMP", "TMPDIR", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	pipe, e := cmd.StderrPipe()
	if e == nil {
		e = cmd.Start()
	}
	if e != nil {
		cancel()
		ln.Close()
		return e
	}
	b.tunnel = t
	b.workers.Add(2)
	go func() {
		defer b.workers.Done()
		if e := t.srv.Serve(ln); e != nil && e != http.ErrServerClosed {
			cancel()
		}
	}()
	go func() {
		defer b.workers.Done()
		timer := time.AfterFunc(60*time.Second, func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if t.state == "starting" {
				cancel()
			}
		})
		defer timer.Stop()
		scan := bufio.NewScanner(pipe)
		for scan.Scan() {
			if origin := quickOrigin.FindString(scan.Text()); origin != "" {
				b.mu.Lock()
				if b.tunnel == t && t.state == "starting" {
					t.origin = strings.TrimRight(origin, " /")
					t.state = "running"
					b.log("临时远程访问地址 " + t.origin)
				}
				b.mu.Unlock()
			}
		}
		if scan.Err() != nil {
			cancel()
		}
		_ = cmd.Wait()
		cancel()
		t.srv.Close()
		b.mu.Lock()
		if b.tunnel == t {
			t.state = "failed"
			t.origin = ""
			t.problem = "cloudflared 已退出，请检查网络、版本和本机配置"
		}
		b.mu.Unlock()
		b.sessions.revokeListener(t.cookie)
	}()
	return nil
}

func (b *Workbench) stopTunnel() {
	b.mu.Lock()
	t := b.tunnel
	b.tunnel = nil
	b.mu.Unlock()
	if t != nil {
		b.sessions.revokeListener(t.cookie)
		t.cancel()
		t.srv.Close()
	}
}

func (b *Workbench) manageTunnel(w http.ResponseWriter, r *http.Request, local bool) {
	if !local {
		fail(w, 403, errors.New("仅本机可以控制临时远程链接"))
		return
	}
	path := filepath.Join(b.root, "remote.json")
	switch r.Method {
	case "GET":
	case "POST":
		var cfg tunnelConfig
		if e := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&cfg); e != nil {
			fail(w, 400, e)
			return
		}
		if e := b.openTunnel(cfg); e != nil {
			fail(w, 400, e)
			return
		}
		data, _ := json.Marshal(cfg)
		if e := hostenv.WritePrivate(path, data); e != nil {
			b.stopTunnel()
			fail(w, 400, e)
			return
		}
	case "DELETE":
		if e := os.Remove(path); e != nil && !os.IsNotExist(e) {
			fail(w, 400, e)
			return
		}
		b.stopTunnel()
	default:
		http.NotFound(w, r)
		return
	}
	_, err := exec.LookPath("cloudflared")
	out := M{"state": "off", "installed": err == nil, "config": tunnelConfig{}}
	b.mu.Lock()
	if t := b.tunnel; t != nil {
		out["state"], out["origin"], out["error"], out["config"] = t.state, t.origin, t.problem, t.config
	}
	b.mu.Unlock()
	reply(w, 200, out)
}

func (b *Workbench) preview(w http.ResponseWriter, r *http.Request) {
	m := M{}
	if r.Method != "GET" {
		var e error
		m, e = read(r, 8192)
		if e != nil {
			fail(w, 400, e)
			return
		}
	}
	b.mu.Lock()
	origin := b.endpoint
	if b.tunnel != nil && b.tunnel.state == "running" {
		origin = b.tunnel.origin
	}
	b.mu.Unlock()
	out, e := b.Owner.PreviewLinks(r, m, origin)
	if e != nil {
		fail(w, 400, e)
		return
	}
	reply(w, 200, out)
}

// StartTemporaryLink is the explicit bqtraind -tunnel option.
func (b *Workbench) StartTemporaryLink(allowTools bool) error {
	return b.openTunnel(tunnelConfig{AllowTools: allowTools})
}
