package native

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"bqtrain/internal/recipe"
)

// Some catalog entries expose REST, not an MCP endpoint. Their definitions
// and destination are fixed in Go. Neither the model nor an imported
// configuration can supply a URL, method, credentials, or an arbitrary body.
func directTools(id string) []any {
	var tools []any
	field := func(n int) M { return M{"type": "string", "minLength": float64(1), "maxLength": float64(n)} }
	limited := func(maximum int) M { return M{"type": "integer", "minimum": float64(1), "maximum": float64(maximum)} }
	handle := func(pattern string) M { v := field(256); v["pattern"] = pattern; return v }
	snow := handle("^[0-9]{1,21}$")
	key := handle("^[a-zA-Z0-9_-]+$")
	calendar := handle("^[-a-zA-Z0-9_+.@]+$")
	page, limit := field(4096), limited(100)
	add := func(name, desc string, edit bool, props M, req ...string) {
		required := []any{}
		for _, r := range req {
			required = append(required, r)
		}
		schema := M{"type": "object", "properties": props, "required": required, "additionalProperties": false}
		tools = append(
			tools,
			M{
				"name":             name,
				"description":      desc,
				"inputSchema":      schema,
				"annotations":      M{"readOnlyHint": !edit},
				"confirm_required": edit,
			},
		)
	}
	switch id {
	case "discord":
		add("list_servers", "列出此 Discord 机器人可访问的服务器。", false, M{"after": snow, "limit": limit})
		add("list_channels", "列出指定 Discord 服务器中的频道。", false, M{"server_id": snow}, "server_id")
		add("list_active_threads", "列出指定服务器的活跃帖子与子区。", false, M{"server_id": snow}, "server_id")
		add(
			"read_messages",
			"查看频道或子区的近期消息，支持按消息 ID 向前翻页。",
			false,
			M{"channel_id": snow, "before": snow, "limit": limit},
			"channel_id",
		)
	case "telegram":
		add("list_chats", "从机器人尚未确认的更新中汇总会话，不改变更新队列。", false, M{"limit": limit})
		chat := handle("^(-?[0-9]+|@[a-zA-Z0-9_]+)$")
		add("read_messages", "查看机器人在此会话待处理的消息。", false, M{"chat_id": chat, "limit": limit}, "chat_id")
		add(
			"send_message",
			"经用户确认后向所选会话发送一条纯文本消息。",
			true,
			M{"chat_id": chat, "text": field(4096), "message_thread_id": limited(2147483647)},
			"chat_id",
			"text",
		)
	case "dropbox":
		add("list_files", "列出文件或文件夹，留空为根目录。下一页仅需传 cursor。", false, M{"path": field(4096), "cursor": page, "limit": limit})
		add(
			"search_files",
			"检索 Dropbox 文件及目录，续页使用 cursor。",
			false,
			M{"query": field(1024), "cursor": page, "limit": limit},
		)
		add("read_file", "读取 Dropbox 中的 UTF-8 文本文件。", false, M{"path": field(4096)}, "path")
	case "gmail":
		add("list_messages", "使用 Gmail 查询语法查找邮件。", false, M{"query": field(2048), "page_token": page, "limit": limit})
		add("get_message", "读取邮件的发件人、主题与正文。", false, M{"message_id": key}, "message_id")
		add("list_threads", "按查询条件列出 Gmail 会话。", false, M{"query": field(2048), "page_token": page, "limit": limit})
		add("get_thread", "查看同一会话内的邮件。", false, M{"thread_id": key}, "thread_id")
		add("list_drafts", "查看草稿列表。", false, M{"page_token": page, "limit": limit})
		add("get_draft", "读取草稿的收件人、主题和正文。", false, M{"draft_id": key}, "draft_id")
		add(
			"create_draft",
			"在 Gmail 保存一封纯文本草稿。不会发送邮件。",
			true,
			M{"to": field(1024), "subject": field(512), "body": field(32768)},
			"to",
			"subject",
			"body",
		)
		add(
			"update_draft",
			"替换指定 Gmail 草稿的收件人、主题和正文。不会发送邮件。",
			true,
			M{"draft_id": key, "to": field(1024), "subject": field(512), "body": field(32768)},
			"draft_id",
			"to",
			"subject",
			"body",
		)
	case "google-drive":
		add(
			"search_files",
			"按名称关键词查找未删除的云端文件。",
			false,
			M{"query": field(1024), "page_token": page, "limit": limit},
			"query",
		)
		add("list_recent_files", "列出最近更新的云端文件。", false, M{"page_token": page, "limit": limit})
		add("get_file", "获取文件名称、类型、更新时间和链接。", false, M{"file_id": key}, "file_id")
		add("read_file", "下载文本文件或将文档、幻灯片导出为文本，电子表格导出为 CSV。", false, M{"file_id": key}, "file_id")
	case "google-calendar":
		add("list_calendars", "列出可访问的日历。", false, M{"page_token": page, "limit": limit})
		add(
			"list_events",
			"查看指定时间段内的日历活动。时间使用 RFC 3339 格式，默认主日历。",
			false,
			M{
				"calendar_id": calendar,
				"time_min":    field(40),
				"time_max":    field(40),
				"query":       field(512),
				"page_token":  page,
				"limit":       limit,
			},
		)
		add("get_event", "查看活动信息，默认查询主日历。", false, M{"calendar_id": calendar, "event_id": key}, "event_id")
	case "google-sheets":
		cell := M{"type": []any{"string", "number", "boolean", "null"}}
		data := M{
			"type":     "array",
			"minItems": float64(1),
			"maxItems": float64(500),
			"items":    M{"type": "array", "minItems": float64(1), "maxItems": float64(200), "items": cell},
		}
		area := handle("^[^/\\\\?#\\x00-\\x1f]+$")
		add("get_spreadsheet", "查看电子表格标题、工作表和范围。", false, M{"spreadsheet_id": key}, "spreadsheet_id")
		add("get_values", "使用 A1 表示法读取区域。", false, M{"spreadsheet_id": key, "range": area}, "spreadsheet_id", "range")
		for _, name := range []string{"update_values", "append_values"} {
			desc := "按行写入指定区域，保留原始值，不解析公式。"
			if name == "append_values" {
				desc = "在区域中的表格末尾追加行，保留原始值，不解析公式。"
			}
			add(
				name,
				desc,
				true,
				M{"spreadsheet_id": key, "range": area, "values": data},
				"spreadsheet_id",
				"range",
				"values",
			)
		}
	case "google-docs":
		add("get_document", "读取文档内容和修订 ID。", false, M{"document_id": key}, "document_id")
		add("create_document", "创建指定标题的空白文档。", true, M{"title": field(512)}, "title")
		add(
			"append_text",
			"在文档正文末尾插入文字。可用 revision_id 条件写入。",
			true,
			M{"document_id": key, "text": field(32768), "revision_id": field(1024)},
			"document_id",
			"text",
		)
		add(
			"replace_all_text",
			"在文档中区分大小写替换全部匹配文本。",
			true,
			M{"document_id": key, "find": field(1024), "replace": field(16384), "revision_id": field(1024)},
			"document_id",
			"find",
			"replace",
		)
	case "google-slides":
		add("get_presentation", "读取演示文稿中的页面及对象。", false, M{"presentation_id": key}, "presentation_id")
		add(
			"get_slide",
			"读取演示文稿中一页的内容。",
			false,
			M{"presentation_id": key, "page_id": handle("^[a-zA-Z0-9_:-]+$")},
			"presentation_id",
			"page_id",
		)
		add("create_presentation", "创建指定标题的演示文稿。", true, M{"title": field(512)}, "title")
		add(
			"append_slide",
			"在演示文稿末尾添加一页空白幻灯片。",
			true,
			M{"presentation_id": key, "revision_id": field(1024)},
			"presentation_id",
		)
		add(
			"replace_all_text",
			"在演示文稿中区分大小写替换全部匹配文本。",
			true,
			M{"presentation_id": key, "find": field(1024), "replace": field(16384), "revision_id": field(1024)},
			"presentation_id",
			"find",
			"replace",
		)
	}
	return tools
}

func validConnectorArgs(schema, args M) bool {
	if args == nil || len(encode(args)) > 13<<20 || schema["type"] != "object" {
		return false
	}
	compiled, err := recipe.CompileLocalSchema(schema)
	return err == nil && compiled.Validate(args) == nil
}

type directClient struct {
	ctx       context.Context
	transport http.RoundTripper
	info      connectorInfo
	token     string
}

var telegramToken = regexp.MustCompile("^[0-9]{1,20}:[A-Za-z0-9_-]{8,256}$")

func (s *Service) directClient(ctx context.Context, info connectorInfo, raw string, h M) (*directClient, error) {
	if !info.native() || info.target != raw {
		return nil, invalidServer
	}
	scheme := "Bearer "
	if info.token() {
		scheme = "Bot "
	}
	auth := str(h, "Authorization")
	key, ok := strings.CutPrefix(auth, scheme)
	if !ok || len(key) < 1 || !validOAuthValue(key) || strings.ContainsAny(key, " \t") ||
		info.id == "telegram" && !telegramToken.MatchString(key) {
		if info.token() {
			return nil, errors.New("请填写有效的机器人令牌")
		}
		return nil, signInRequired
	}
	transport := s.mcpTransport
	if transport == nil {
		transport = authorizationClient.Transport
	}
	return &directClient{ctx, transport, info, key}, nil
}

func (c *directClient) request(method, path string, q url.Values, body any, plain bool) (any, error) {
	endpoint := c.info.target
	auth := "Bearer " + c.token
	switch c.info.id {
	case "telegram":
		endpoint += "/bot" + c.token
		auth = ""
	case "discord":
		auth = "Bot " + c.token
	case "dropbox":
		if plain {
			endpoint = "https://content.dropboxapi.com/2"
		}
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var payload io.Reader
	if body != nil && !plain {
		payload = strings.NewReader(encode(body))
	}
	req, e := http.NewRequestWithContext(c.ctx, method, endpoint+path, payload)
	if e != nil {
		return nil, invalidServer
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.info.id == "dropbox" && plain {
		// Dropbox-API-Arg is JSON in an ASCII header, including surrogate
		// pairs when file names contain supplementary characters.
		req.Header.Set("Dropbox-API-Arg", asciiJSON(body))
	}
	req.Header.Set("User-Agent", "BQTrain/1.0")
	// A single round trip, never follow redirects (including download URLs).
	// Do not return transport errors, request URLs, or error bodies with secrets.
	res, e := c.transport.RoundTrip(req)
	if e != nil {
		return nil, fmt.Errorf("%s 连接失败，请检查网络和访问权限", c.info.name)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return nil, errors.New("授权失效或权限不足，请重新连接并确认应用权限")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if c.info.id == "telegram" && res.StatusCode == 409 {
			return nil, errors.New("Telegram 机器人配置了 webhook 或已有轮询，无法查看更新。未更改机器人设置")
		}
		return nil, fmt.Errorf("%s 请求未成功，HTTP %d", c.info.name, res.StatusCode)
	}
	const max = 4 << 20
	data, e := io.ReadAll(io.LimitReader(res.Body, max+1))
	if e != nil || len(data) > max || bytes.Contains(data, []byte(c.token)) {
		return nil, invalidMCP
	}
	if plain {
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return nil, errors.New("当前仅支持读取 UTF-8 文本文件")
		}
		return string(data), nil
	}
	var result any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if decoder.Decode(&result) != nil || decoder.Decode(new(any)) != io.EOF || strings.Contains(encode(result), c.token) {
		return nil, invalidMCP
	}
	if c.info.id == "telegram" {
		if obj(result)["ok"] != true {
			return nil, invalidMCP
		}
		result = obj(result)["result"]
	}
	return result, nil
}
func asciiJSON(v any) string {
	var out strings.Builder
	for _, r := range encode(v) {
		switch {
		case r <= 126:
			out.WriteRune(r)
		case r <= 0xffff:
			fmt.Fprintf(&out, "\\u%04x", r)
		default:
			r -= 65536
			fmt.Fprintf(&out, "\\u%04x\\u%04x", 0xd800+r/1024, 0xdc00+r%1024)
		}
	}
	return out.String()
}

func (s *Service) discoverConnector(ctx context.Context, appID, raw string, h M, legacy bool) ([]any, bool, error) {
	info := knownConnector(appID)
	if appID != "" && (info.id == "" || info.target != raw) {
		return nil, false, invalidServer
	}
	if info.native() {
		client, e := s.directClient(ctx, info, raw, h)
		if e != nil {
			return nil, false, e
		}
		verified, e := client.verify()
		if e != nil {
			return nil, verified, e
		}
		return directTools(info.id), verified, nil
	}
	client, e := openMCP(ctx, raw, h, legacy)
	if e != nil {
		return nil, false, e
	}
	defer client.cleanup()
	tools, e := client.discover()
	return tools, true, e
}
func connectorTool(cfg M, name string) M {
	for _, v := range list(cfg["tools"]) {
		if obj(v)["name"] == name {
			return obj(v)
		}
	}
	return nil
}
func (s *Service) callConnector(ctx context.Context, cfg, headers M, name string, args M) (M, error) {
	def := connectorTool(cfg, name)
	if !s.owner() || ctx.Err() != nil || cfg["is_enabled"] != true || def == nil || connectorDisabled(cfg, name) ||
		!validConnectorArgs(obj(def["inputSchema"]), args) {
		return nil, noAccess
	}
	if cfg["builtin_id"] != nil {
		if cfg["editor_mode"] == "bridge" {
			return s.sceneCall(ctx, cfg, name, args)
		}
		h, e := editorHeaders(cfg)
		if e != nil {
			return nil, e
		}
		headers = h
	}
	info := knownConnector(str(cfg, "connector_id"))
	if info.native() {
		if encode(directTools(info.id)) != encode(cfg["tools"]) {
			return nil, errors.New("工具定义已改变，请重新刷新并授权")
		}
		direct, e := s.directClient(ctx, info, str(cfg, "url"), headers)
		if e != nil {
			return nil, e
		}
		v, e := direct.call(name, args)
		if e != nil {
			return nil, e
		}
		return M{"structuredContent": v}, nil
	}
	c, e := openMCP(ctx, str(cfg, "url"), headers, cfg["legacy_sse"] == true)
	if e != nil {
		return nil, e
	}
	defer c.cleanup()
	tools, e := c.discover()
	if e != nil {
		return nil, e
	}
	if encode(scopedConnectorTools(cfg, tools)) != encode(cfg["tools"]) {
		return nil, errors.New("MCP 工具定义已改变，请重新刷新并授权")
	}
	if !s.owner() || ctx.Err() != nil {
		return nil, noAccess
	}
	reply, e := c.rpc("tools/call", M{"name": name, "arguments": args}, false)
	if e != nil || reply["isError"] == true {
		return nil, invalidMCP
	}
	return reply, nil
}
