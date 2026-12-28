package native

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	webview "bqtrain/internal/browse"
)

type connectorViews struct {
	sync.Mutex
	active map[string]*connectorView
}
type connectorView struct {
	sync.Mutex
	ctx                                              context.Context
	stop                                             func()
	browser                                          *webview.Browser
	id, tab, server, revision, tool, thread, project string
	proposal                                         M
	nonce                                            string
}

func appMarkup(result M, uri string) (string, error) {
	for _, raw := range list(result["contents"]) {
		data := obj(raw)
		if str(data, "uri") != uri {
			continue
		}
		typ, params, e := mime.ParseMediaType(str(data, "mimeType"))
		if e != nil || typ != "text/html" || params["profile"] != "mcp-app" {
			continue
		}
		doc := str(data, "text")
		if doc == "" {
			b, e := base64.StdEncoding.DecodeString(str(data, "blob"))
			if e != nil {
				continue
			}
			doc = string(b)
		}
		if len(doc) > 0 && len(doc) <= 2<<20 && utf8.ValidString(doc) {
			return doc, nil
		}
	}
	return "", errors.New("服务器没有提供匹配的 MCP 应用 HTML 资源")
}

func (s *Service) appAccess(ctx context.Context, v *connectorView) (M, error) {
	if !s.owner() || !s.cfg.Tools || s.member != nil || ctx.Err() != nil {
		return nil, noAccess
	}
	cfg, e := connector(s.db, v.server)
	if e != nil || str(cfg, "updated_at") != v.revision || cfg["is_enabled"] != true || connectorDisabled(cfg, v.tool) ||
		str(connectorTool(cfg, v.tool), "ui_uri") == "" {
		return nil, noAccess
	}
	if v.thread != "" && !scopeExists(s.db, "threads/"+v.thread) {
		return nil, noAccess
	}
	project, e := projectToolScope(
		s.db,
		M{"thread_id": v.thread, "project_id": v.project, "mcp_enabled": true, "mcp_server_ids": []any{v.server}},
	)
	if e != nil || v.project != "" && project != v.project {
		return nil, noAccess
	}
	v.project = project
	return cfg, nil
}
func (s *Service) loadAppDocument(ctx context.Context, cfg M, tool string, m M) (string, error) {
	def := connectorTool(cfg, tool)
	uri := str(def, "ui_uri")
	id := str(cfg, "id")
	h, e := s.headers(s.db, id)
	if cfg["builtin_id"] != nil {
		h, e = editorHeaders(cfg)
	}
	if e != nil {
		return "", e
	}
	h, e = s.authorizeConnector(ctx, cfg, h)
	if e != nil {
		return "", e
	}
	session, e := openMCP(ctx, str(cfg, "url"), h, cfg["legacy_sse"] == true)
	if e != nil {
		return "", e
	}
	defer session.cleanup()
	live, e := session.discover()
	if e != nil {
		return "", e
	}
	if encode(scopedConnectorTools(cfg, live)) != encode(cfg["tools"]) {
		return "", errors.New("工具定义已更改，请刷新并重新授权")
	}
	result, e := session.rpc("resources/read", M{"uri": uri}, false)
	if e != nil {
		return "", e
	}
	html, e := appMarkup(result, uri)
	if e != nil {
		return "", e
	}
	p := M{"theme": "light", "info": M{"tool": def}}
	if m["theme"] == "dark" {
		p["theme"] = "dark"
	}
	if input, ok := m["input"].(M); ok {
		p["input"] = input
	}
	if text := str(m, "result"); text != "" {
		output := M{"content": []M{{"type": "text", "text": text}}}
		var data any
		if json.Unmarshal([]byte(text), &data) == nil {
			switch data.(type) {
			case M:
				output["structuredContent"] = data
			case []any:
				output["content"] = data
			}
		}
		p["output"] = output
	}
	return webview.AppDocument(html, p)
}

func (s *Service) startConnectorView(r *http.Request, id string, m M) (M, error) {
	if m["confirmed"] != true || str(m, "if_updated_at") == "" {
		return nil, noAccess
	}
	v := &connectorView{
		id:       randomID(),
		server:   id,
		tool:     str(m, "tool_name"),
		revision: str(m, "if_updated_at"),
		thread:   str(m, "thread_id"),
		project:  str(m, "project_id"),
	}
	cfg, e := s.appAccess(r.Context(), v)
	if e != nil {
		return nil, e
	}
	resources := []string{id}
	if v.thread != "" {
		resources = append(resources, "threads/"+v.thread)
	}
	if v.project != "" {
		resources = append(resources, "projects/"+v.project)
	}
	life, release := s.agentContext(s.ctx, resources...)
	ctx, cancel := context.WithTimeout(life, 15*time.Minute)
	v.ctx = ctx
	v.stop = func() { cancel(); release() }
	v.browser = webview.New(ctx, false)
	hub := &s.mcpViews
	hub.Lock()
	if len(hub.active) >= 3 {
		hub.Unlock()
		v.stop()
		return nil, errors.New("请先关闭不使用的应用面板")
	}
	if hub.active == nil {
		hub.active = map[string]*connectorView{}
	}
	hub.active[v.id] = v
	hub.Unlock()
	s.wg.Go(func() {
		<-ctx.Done()
		v.browser.Close()
		release()
		hub.Lock()
		delete(hub.active, v.id)
		hub.Unlock()
	})
	v.Lock()
	defer v.Unlock()
	success := false
	defer func() {
		if !success {
			v.stop()
		}
	}()
	viewCtx, stop := context.WithTimeout(ctx, 45*time.Second)
	defer stop()
	detach := context.AfterFunc(r.Context(), stop)
	defer detach()
	if _, e = s.appAccess(viewCtx, v); e != nil {
		return nil, e
	}
	doc, e := s.loadAppDocument(viewCtx, cfg, v.tool, m)
	if e != nil {
		return nil, e
	}
	frame, e := v.browser.Do(viewCtx, webview.Command{Action: "open", Width: 960, Height: 600, HTML: doc, App: true})
	if e != nil {
		return nil, e
	}
	v.tab = str(frame, "id")
	success = true
	return v.snapshot(frame), nil
}

func (v *connectorView) snapshot(frame M) M {
	req := obj(frame["proposal"])
	if len(req) == 0 {
		v.proposal = nil
		v.nonce = ""
	} else if encode(req) != encode(v.proposal) {
		v.proposal = req
		v.nonce = randomID()
	}
	delete(frame, "tabs")
	delete(frame, "id")
	frame["connection"] = v.id
	frame["request_id"] = v.nonce
	return frame
}

func (s *Service) answerApp(ctx context.Context, cfg M, v *connectorView, m M) (M, error) {
	if v.nonce == "" || v.nonce != str(m, "request_id") || v.proposal == nil {
		return nil, noAccess
	}
	proposal := v.proposal
	v.nonce = ""
	reply := M{"id": proposal["id"]}
	reject := func(text string) (M, error) { reply["error"] = M{"code": -32000, "message": text}; return reply, nil }
	if m["approved"] != true {
		return reject("用户已拒绝")
	}
	p := obj(proposal["params"])
	switch proposal["method"] {
	case "ui/open-link":
		u, e := url.Parse(str(p, "url"))
		if e != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || len(u.String()) > 4096 {
			return reject("只能打开 HTTPS 地址")
		}
		reply["result"] = M{}
	case "tools/call":
		name := str(p, "name")
		def := connectorTool(cfg, name)
		if def == nil || def["model_only"] == true || connectorDisabled(cfg, name) ||
			slices.ContainsFunc(
				list(cfg["image_input_mappings"]),
				func(entry any) bool { return obj(entry)["tool"] == name },
			) {
			return reject("当前工具不允许界面调用")
		}
		args, ok := p["arguments"].(M)
		if p["arguments"] == nil {
			args = M{}
		} else if !ok {
			return reject("工具参数无效")
		}
		h, e := s.headers(s.db, v.server)
		if e != nil {
			return nil, e
		}
		h, e = s.authorizeConnector(ctx, cfg, h)
		if e != nil {
			return reject("请重新登录")
		}
		result, e := s.callConnector(ctx, cfg, h, name, args)
		if e != nil {
			return reject(e.Error())
		}
		reply["result"] = result
	default:
		return reject("未知的请求")
	}
	return reply, nil
}

func (s *Service) appRoute(r *http.Request, id, op string, m M) (any, error) {
	if !s.cfg.Tools || s.member != nil || location(r.Context()).Remote || r.Method != "POST" || !s.owner() {
		return nil, noAccess
	}
	if op == "ui-resource" {
		return s.startConnectorView(r, id, m)
	}
	hub := &s.mcpViews
	hub.Lock()
	v := hub.active[str(m, "connection")]
	hub.Unlock()
	if v == nil || v.server != id || v.ctx.Err() != nil {
		return nil, noAccess
	}
	if op == "ui-close" {
		v.stop()
		return M{"ok": true}, nil
	}
	v.Lock()
	defer v.Unlock()
	ctx, stop := context.WithTimeout(v.ctx, 50*time.Second)
	defer stop()
	detach := context.AfterFunc(r.Context(), stop)
	defer detach()
	cfg, e := s.appAccess(ctx, v)
	if e != nil {
		v.stop()
		return nil, e
	}
	var cmd webview.Command
	switch op {
	case "ui-tool-call":
		cmd.Action = "frame"
		cmd.AppReply, e = s.answerApp(ctx, cfg, v, m)
		if e != nil {
			return nil, e
		}
	case "ui-frame":
		if json.Unmarshal([]byte(encode(m)), &cmd) != nil ||
			!slices.Contains(strings.Fields("frame click key type scroll hover down up"), cmd.Action) {
			return nil, noAccess
		}
	default:
		return nil, noAccess
	}
	cmd.ID, cmd.App, cmd.Expect = v.tab, true, ""
	frame, e := v.browser.Do(ctx, cmd)
	if e != nil {
		v.stop()
		return nil, e
	}
	return v.snapshot(frame), nil
}
