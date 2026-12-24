package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Client keeps the engine credentials in Go, separate from the renderer.
// Requests are always made against the configured origin, including downloads.
type Client struct {
	Origin      string
	http        *http.Client
	mu          sync.Mutex
	tokens      tokens
	nextRefresh time.Time
}

var ErrCredentials = errors.New("Studio 登录凭据无效，请检查账号或密码")

var ErrChangeRequired = errors.New("首次登录需要设置新密码")

type tokens struct {
	Access     string `json:"access_token"`
	Refresh    string `json:"refresh_token"`
	MustChange bool   `json:"must_change_password"`
}

func NewClient(origin string) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(origin), "/"))
	if err != nil || u.Hostname() == "" || u.Path != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return nil, errors.New("请填写 Studio 服务根地址，不要包含路径、凭据或查询参数")
	}
	loopback := net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost"
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return nil, errors.New("远程 Studio 需要 HTTPS，本机可用 http://127.0.0.1")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if loopback {
		tr.Proxy = nil
	}
	tr.MaxIdleConnsPerHost = 16
	tr.DisableCompression = true
	return &Client{Origin: u.String(), http: &http.Client{Transport: tr, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (c *Client) Close() { c.http.CloseIdleConnections() }

func (c *Client) auth(ctx context.Context, endpoint string, body any) (tokens, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	data, err := json.Marshal(body)
	if err != nil {
		return tokens{}, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Origin+"/api/auth/"+endpoint, bytes.NewReader(data))
	if err != nil {
		return tokens{}, err
	}
	r.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(r)
	if err != nil {
		return tokens{}, err
	}
	defer res.Body.Close()
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return tokens{}, ErrCredentials
	}
	if res.StatusCode != http.StatusOK {
		return tokens{}, fmt.Errorf("Studio 暂时无法认证（HTTP %d），请稍后重试", res.StatusCode)
	}
	var t tokens
	if err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&t); err != nil || t.Access == "" {
		return tokens{}, errors.New("当前地址没有返回有效的 Studio 会话")
	}

	return t, nil
}

func (c *Client) Login(ctx context.Context, username, password string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, err := c.auth(ctx, "login", map[string]string{"username": username, "password": password})
	if err == nil {
		c.set(t)
		if t.MustChange {
			return ErrChangeRequired
		}
	}
	return err
}

func (c *Client) set(t tokens) {
	c.tokens = t
	c.nextRefresh = time.Now().Add(10 * time.Minute)
}

func (c *Client) bearer(ctx context.Context, stale string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tokens.MustChange {
		return "", ErrChangeRequired
	}
	if c.tokens.Access == "" {
		return "", errors.New("请先连接 Studio")
	}
	if stale == c.tokens.Access || time.Now().After(c.nextRefresh) {
		t, err := c.auth(ctx, "refresh", map[string]string{"refresh_token": c.tokens.Refresh})
		if err != nil {
			return "", err
		}
		c.set(t)
	}
	return c.tokens.Access, nil
}

// Only public service route prefixes are available to the Vue app. Never
// accept an absolute URL or pass authentication through to a redirect.
func ValidPath(path string) bool {
	u, err := url.ParseRequestURI(path)
	if err != nil || u.IsAbs() || u.Host != "" || strings.ContainsAny(u.Path, "\\\r\n\x00") {
		return false
	}
	if !strings.HasPrefix(u.Path, "/api/") && !strings.HasPrefix(u.Path, "/v1/") {
		return false
	}
	// A {model_name:path} parameter can be an encoded absolute checkpoint
	// path. Allow its leading slash only on the Studio model lookup routes.
	if strings.Contains(u.Path, "//") {
		ok := false
		for _, prefix := range []string{
			"/api/picker/chat-template/", "/api/models/config/", "/api/models/loras/", "/api/models/check-vision/",
			"/api/models/check-embedding/", "/api/inference/models/", "/v1/models/",
		} {
			if strings.HasPrefix(u.Path, prefix+"/") && !strings.Contains(u.Path[len(prefix):], "//") {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == ".." || part == "." {
			return false
		}
	}
	return true
}

func (c *Client) Do(r *http.Request) (*http.Response, error) {
	path := r.URL.RequestURI()
	if !ValidPath(path) {
		return nil, errors.New("无效的 Studio 请求路径")
	}
	token, err := c.bearer(r.Context(), "")
	if err != nil {
		return nil, err
	}
	req := r.Clone(r.Context())
	req.URL, err = url.Parse(c.Origin + path)
	if err != nil {
		return nil, err
	}
	req.Host = req.URL.Host
	req.RequestURI = ""
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := c.http.Do(req)
	if err != nil || res.StatusCode != 401 {
		return res, err
	}
	// Only retry reads and requests which can be replayed exactly.
	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		return res, nil
	}
	res.Body.Close()
	token, err = c.bearer(req.Context(), token)
	if err != nil {
		return nil, err
	}
	if req.GetBody != nil {
		req.Body, err = req.GetBody()
		if err != nil {
			return nil, err
		}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return c.http.Do(req)
}

func (c *Client) Get(ctx context.Context, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("%s (HTTP %d)", path, res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(v)
}

// LocalWebSession logs into an additional, independent Studio web session.
// Only the managed localhost instance can use our generated password.
func (c *Client) LocalWebSession(ctx context.Context, root string) (string, string, error) {
	if !strings.HasPrefix(c.Origin, "http://127.0.0.1:") {
		return "", "", errors.New("需要本地服务")
	}
	pass, _, err := credential(root)
	if err != nil || pass == "" {
		return "", "", err
	}
	t, err := c.auth(ctx, "login", map[string]string{"username": "unsloth", "password": pass})
	if t.MustChange {
		return "", "", ErrChangeRequired
	}
	return t.Access, t.Refresh, err
}

// ChangePassword consumes the replacement session returned by Studio. Only the
// owner of our own managed loopback service has a persistent desktop password.
func (c *Client) ChangePassword(ctx context.Context, current, next, localRoot string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tokens.Access == "" {
		return errors.New("登录后才能设置密码")
	}
	if localRoot != "" {
		if !strings.HasPrefix(c.Origin, "http://127.0.0.1:") {
			return errors.New("仅支持在本机保存桌面登录")
		}
		if current == "" {
			pass, _, err := credential(localRoot)
			if err != nil || pass == "" {
				return errors.New("请提供当前密码")
			}
			current = pass
		}
	}
	if next == "" || current == "" || current == next {
		return errors.New("新密码不能为空或与原密码相同")
	}
	body, err := json.Marshal(map[string]string{"current_password": current, "new_password": next})
	if err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Origin+"/api/auth/change-password", bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+c.tokens.Access)
	response, err := c.http.Do(r)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized {
		return errors.New("当前密码不正确，或登录已过期")
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("修改密码失败（HTTP %d），请检查密码长度和空格", response.StatusCode)
	}
	var token tokens
	if err = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&token); err != nil || token.Access == "" || token.MustChange {
		return errors.New("服务未返回新的登录状态，请重新连接")
	}
	c.set(token)
	if localRoot != "" {
		if err = WritePrivate(filepath.Join(localRoot, "local.key"), []byte(next)); err != nil {
			return fmt.Errorf("密码已更新，但自动登录信息无法保存，下次需要手动登录: %w", err)
		}
	}
	return nil
}
