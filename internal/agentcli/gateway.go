package agentcli

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

type Target struct {
	Base, Key, Model string
	Context          int
}
type gateway struct {
	target      Target
	opt         Options
	token, host string
}

func value(m object, key string) string { v, _ := m[key].(string); return v }
func dict(v any) object                 { m, _ := v.(object); return m }
func array(v any) []any                 { a, _ := v.([]any); return a }
func integer(m object, key string) int {
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}
func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func reject(w http.ResponseWriter, status int, message string) {
	reply(w, status, object{"type": "error", "error": object{"message": message, "type": "invalid_request_error"}})
}

// This client never redirects credentials, including when a configured
// endpoint issues a same-site redirect to a different path.
var upstream = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (t Target) request(ctx context.Context, path string, body object) (*http.Response, error) {
	method := "GET"
	var reader io.Reader
	if body != nil {
		method = "POST"
		reader = strings.NewReader(renderJSON(body))
	}
	req, e := http.NewRequestWithContext(ctx, method, t.Base+path, reader)
	if e != nil {
		return nil, errors.New("服务地址无效")
	}
	req.Header.Set("Content-Type", "application/json")
	if t.Key != "" {
		req.Header.Set("Authorization", "Bearer "+t.Key)
	}
	res, e := upstream.Do(req)
	if e != nil {
		return nil, errors.New("无法连接 BQTrain 推理接口")
	}
	return res, nil
}
func resolve(ctx context.Context, o Options) (Target, error) {
	var t Target
	base, e := NormalizeEndpoint(o.Endpoint)
	if e != nil {
		return t, e
	}
	u, _ := url.Parse(base)
	if o.APIKey == "" && u.Scheme != "http" {
		return t, errors.New("请设置 BQTRAIN_API_KEY 环境变量")
	}
	t.Base, t.Key = base, o.APIKey
	timeout, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, e := t.request(timeout, "/models", nil)
	if e != nil {
		return t, e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return t, fmt.Errorf("读取授权模型失败，HTTP %d。请检查服务地址和 BQTRAIN_API_KEY", res.StatusCode)
	}
	var list object
	if json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&list) != nil {
		return t, errors.New("模型列表无效")
	}
	for _, item := range array(list["data"]) {
		row := dict(item)
		id := value(row, "id")
		caps := dict(row["capabilities"])
		if caps["embeddings"] == true || caps["systemone"] == true || id == "" || !safeText(id) ||
			strings.HasPrefix(id, "-") {
			continue
		}
		if o.Model != "" && o.Model != id || o.Model == "" && row["loaded"] == false {
			continue
		}
		t.Model, t.Context = id, integer(row, "context_length")
		return t, nil
	}
	return t, errors.New("没有可用的授权聊天模型，请先加载模型或选择可自动加载的模型 ID")
}

func startGateway(ctx context.Context, t Target, opt Options) (string, string, func(), error) {
	if t.Model == "" {
		return "", "", nil, errors.New("请选择模型")
	}
	base, e := NormalizeEndpoint(t.Base)
	if e != nil {
		return "", "", nil, e
	}
	t.Base = base
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return "", "", nil, e
	}
	key := make([]byte, 32)
	rand.Read(key)
	g := &gateway{target: t, opt: opt, token: "bqt-" + hex.EncodeToString(key), host: listener.Addr().String()}
	srv := &http.Server{
		Handler:           g,
		ReadHeaderTimeout: 6 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      31 * time.Minute,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(listener) }()
	hook := context.AfterFunc(ctx, func() { _ = srv.Close() })
	closeGateway := func() { hook(); _ = srv.Close(); <-done }
	return "http://" + g.host + "/v1", g.token, closeGateway, nil
}

func (g *gateway) allows(r *http.Request) bool {
	if r.Host != g.host || r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		return false
	}
	var tokens []string
	for _, auth := range r.Header.Values("Authorization") {
		if !strings.HasPrefix(auth, "Bearer ") {
			return false
		}
		tokens = append(tokens, strings.TrimPrefix(auth, "Bearer "))
	}
	tokens = append(tokens, r.Header.Values("X-Api-Key")...)
	if g.opt.Agent == "antigravity" {
		tokens = append(tokens, r.Header.Values("X-Goog-Api-Key")...)
		tokens = append(tokens, r.URL.Query()["key"]...)
	}
	if len(tokens) == 0 {
		return false
	}
	for _, v := range tokens {
		if subtle.ConstantTimeCompare([]byte(v), []byte(g.token)) != 1 {
			return false
		}
	}
	return true
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !g.allows(r) {
		reject(w, 401, "Unauthorized")
		return
	}
	path := r.URL.Path
	if r.Method == "GET" && path == "/v1/models" {
		row := object{"id": g.target.Model, "object": "model", "owned_by": "bqtrain", "context_length": g.target.Context}
		reply(w, 200, object{"object": "list", "data": []object{row}})
		return
	}
	if r.Method != "POST" {
		http.NotFound(w, r)
		return
	}
	var body object
	data, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
	if e != nil || json.Unmarshal(data, &body) != nil || body == nil {
		reject(w, 400, "Invalid request")
		return
	}
	if g.opt.Agent == "antigravity" &&
		(strings.HasPrefix(path, "/v1beta/models/") || strings.HasPrefix(path, "/v1/models/")) {
		g.gemini(w, r, body)
		return
	}
	if !slices.Contains(
		[]string{"/v1/messages", "/v1/messages/count_tokens", "/v1/chat/completions", "/v1/responses"},
		path,
	) {
		http.NotFound(w, r)
		return
	}
	if path == "/v1/responses" {
		body["store"] = false
		// A local endpoint cannot run provider-hosted search or shell tools.
		var clientTools []any
		for _, raw := range array(body["tools"]) {
			switch dict(raw)["type"] {
			case "function", "custom":
				clientTools = append(clientTools, raw)
			}
		}
		if len(clientTools) == 0 {
			delete(body, "tools")
			delete(body, "tool_choice")
		} else {
			body["tools"] = clientTools
		}
	}
	if path == "/v1/chat/completions" {
		// Several OpenAI-compatible clients send these optional fields even
		// when the backing service does not maintain any server-side history.
		for _, key := range []string{"store", "metadata", "service_tier", "prompt_cache_key", "safety_identifier"} {
			delete(body, key)
		}
		for key, v := range body {
			if v == nil {
				delete(body, key)
			}
		}
	}
	g.tune(body, path)
	res, e := g.target.request(r.Context(), strings.TrimPrefix(path, "/v1"), body)
	if e != nil {
		reject(w, 502, "Inference unavailable")
		return
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if res.StatusCode >= 400 {
			reject(
				w,
				res.StatusCode,
				"BQTrain rejected the request. Check model availability, permissions, and context length.",
			)
		} else {
			reject(w, 502, "Unexpected redirect")
		}
		return
	}
	w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
	w.WriteHeader(res.StatusCode)
	buf := make([]byte, 32768)
	for {
		n, e := res.Body.Read(buf)
		if n > 0 {
			if _, err := w.Write(buf[:n]); err != nil {
				return
			}
			if body["stream"] == true {
				if err := http.NewResponseController(w).Flush(); err != nil {
					return
				}
			}
		}
		if e != nil {
			return
		}
	}
}
func (g *gateway) tune(m object, path string) {
	m["model"] = g.target.Model
	if g.opt.Output > 0 && !strings.HasSuffix(path, "count_tokens") {
		key := "max_tokens"
		if path == "/v1/responses" {
			key = "max_output_tokens"
		}
		if m["max_completion_tokens"] != nil {
			key = "max_completion_tokens"
		}
		if val := integer(m, key); val <= 0 || val > g.opt.Output {
			m[key] = g.opt.Output
		}
	}
	if g.opt.Reasoning == "on" || g.opt.Reasoning == "off" {
		m["enable_thinking"] = g.opt.Reasoning == "on"
	}
	if g.opt.Effort != "" {
		m["reasoning_effort"] = g.opt.Effort
	}
}
