package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type connection struct {
	service *Service
	config  M
	key     string
}

// Resolve the endpoint and its key in the same SQLite snapshot, even when
// the provider settings are being edited. Never accept routing overrides.
func (s *Service) externalServer(id, model string) (*server, error) {
	if id == "" || strings.TrimSpace(model) == "" {
		return nil, errors.New("缺少提供商或模型标识")
	}
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	p, e := providerByID(tx, id)
	if e != nil {
		return nil, e
	}
	if p["native"] != true {
		return nil, pass
	}
	if p["is_enabled"] != true {
		return nil, errors.New("提供商已停用")
	}
	if s.member != nil && !allowedMemberProvider(p) &&
		obj(s.member.host.get(clientPolicyKey, nil))["managed_urls"] != true {
		return nil, noAccess
	}
	if e = validateProvider(p); e != nil {
		return nil, e
	}
	key, e := s.secret(tx, providerKey, id, "")
	if e != nil || key == "" && p["has_api_key"] == true {
		return nil, invalidCredential
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	if p["first_token_timeout_minutes"] == nil {
		p["first_token_timeout_minutes"] = s.get("first_token_timeout_minutes", 20)
	}
	con, e := s.providerConnection(s.ctx, p, key)
	if e != nil {
		return nil, e
	}
	if p["local_account"] == true && !providerOffers(p, model) {
		return nil, errors.New("请先同步账户并选择可用模型")
	}
	return &server{id: model, external: &con}, nil
}

func externalTarget(value string) (string, string) {
	parts := strings.SplitN(value, "::", 3)
	if len(parts) != 3 || parts[0] != "external" || parts[1] == "" {
		return "", ""
	}
	model, e := url.PathUnescape(parts[2])
	if e != nil || model == "" {
		return "", ""
	}
	return parts[1], model
}

var providerClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}
var badReply = errors.New("外部模型返回无效或不完整的响应")

type providerHTTPError int

func (e providerHTTPError) Error() string {
	return fmt.Sprintf("外部模型请求失败 HTTP %d", int(e))
}

func (c connection) request(ctx context.Context, path string, body M) (*http.Response, error) {
	switch c.config["provider_type"] {
	case "openai_codex":
		return c.planResponse(ctx, path, body)
	case "github_copilot", "claude_agent":
		return nil, noAccess
	}
	var r io.Reader
	method := "GET"
	if body != nil {
		method = "POST"
		r = strings.NewReader(encode(body))
	}
	req, e := http.NewRequestWithContext(ctx, method, str(c.config, "base_url")+path, r)
	if e != nil {
		return nil, errors.New("提供商地址无效")
	}
	for k, v := range obj(c.config["extra_headers"]) {
		req.Header.Set(k, v.(string))
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.config["provider_type"] == "anthropic" && path == "/models" {
		req.Header.Del("Authorization")
		req.Header.Set("x-api-key", c.key)
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	res, e := providerClient.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("无法连接模型提供商，请检查地址和网络")
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, providerHTTPError(res.StatusCode)
	}
	return res, nil
}

func (c connection) json(body io.Reader) (M, error) {
	b, e := io.ReadAll(io.LimitReader(body, (32<<20)+1))
	var data M
	if e != nil || len(b) > 32<<20 || json.Unmarshal(b, &data) != nil || data == nil || data["error"] != nil ||
		c.key != "" && strings.Contains(encode(data), c.key) {
		return nil, badReply
	}
	return data, nil
}

func (c connection) modelEntries(ctx context.Context) ([]any, error) {
	switch c.config["provider_type"] {
	case "github_copilot":
		return c.copilotModels(ctx)
	case "claude_agent":
		return claudeModels()
	}
	res, e := c.request(ctx, "/models", nil)
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	data, e := c.json(res.Body)
	if e != nil {
		return nil, e
	}
	if c.config["provider_type"] == "openai_codex" {
		v := []any{}
		for _, raw := range list(data["models"]) {
			item := obj(raw)
			if item["visibility"] != "list" || str(item, "slug") == "" {
				continue
			}
			v = append(
				v,
				M{
					"id":             item["slug"],
					"display_name":   item["display_name"],
					"context_length": item["context_window"],
					"tools":          true,
					"reasoning":      item["supported_reasoning_levels"] != nil,
				},
			)
		}
		return v, nil
	}
	items, ok := data["data"].([]any)
	if !ok {
		return nil, badReply
	}
	return items, nil
}

func (c connection) models(ctx context.Context) ([]M, error) {
	items, err := c.modelEntries(ctx)
	if err != nil {
		return nil, err
	}
	return modelIDs(items), nil
}

func modelIDs(items []any) []M {
	out := []M{}
	seen := map[string]bool{}
	for _, v := range items {
		id := strings.TrimSpace(str(obj(v), "id"))
		if id != "" && !seen[id] {
			out = append(out, M{"id": id})
			seen[id] = true
		}
	}
	return out
}

func (c connection) payload(m M) (M, error) {
	if c.config["api_type"] == "systemone" {
		return nil, errors.New("此连接用于 SystemOne 结构化决策，请在决策模型中调用")
	}
	b := M{}
	for _, k := range []string{"model", "stream", "temperature", "top_p", "max_tokens", "presence_penalty", "frequency_penalty", "seed", "stop", "response_format", "reasoning_effort"} {
		if v := m[k]; v != nil {
			b[k] = v
		}
	}
	if limit := num(c.config, "max_output_tokens"); limit > 0 &&
		(num(b, "max_tokens") <= 0 || num(b, "max_tokens") > limit) {
		b["max_tokens"] = limit
	}
	responses := c.config["api_type"] == "responses"
	messages := []M{}
	for _, v := range list(m["messages"]) {
		msg := obj(v)
		role := str(msg, "role")
		if role != "system" && role != "user" && role != "assistant" && role != "developer" {
			return nil, errors.New("请启用本机工具")
		}
		content := msg["content"]
		if responses {
			if _, ok := content.(string); !ok {
				parts := []M{}
				for _, part := range list(content) {
					p := obj(part)
					switch p["type"] {
					case "text":
						parts = append(parts, M{"type": "input_text", "text": p["text"]})
					case "image_url":
						parts = append(parts, M{"type": "input_image", "image_url": obj(p["image_url"])["url"]})
					default:
						return nil, errors.New("Responses 不支持此附件类型，请切换协议")
					}
				}
				content = parts
			}
		}
		messages = append(messages, M{"role": role, "content": content})
	}
	if len(messages) == 0 {
		return nil, errors.New("消息不能为空")
	}
	if responses {
		b["input"] = messages
		b["store"] = false
		if v := b["response_format"]; v != nil {
			b["text"] = M{"format": v}
		}
		if v := b["max_tokens"]; v != nil {
			b["max_output_tokens"] = v
		}
		if v := b["reasoning_effort"]; v != nil {
			b["reasoning"] = M{"effort": v}
		}
		for _, k := range []string{"response_format", "max_tokens", "reasoning_effort", "seed", "presence_penalty", "frequency_penalty", "stop"} {
			delete(b, k)
		}
		return b, nil
	}
	b["messages"] = messages
	if m["stream"] == true && c.config["request_usage"] == true {
		b["stream_options"] = M{"include_usage": true}
	}
	thinking, explicit := m["enable_thinking"].(bool)
	style := obj(c.config["reasoning_config"])
	if c.config["provider_type"] == "openai" && b["max_tokens"] != nil {
		b["max_completion_tokens"] = b["max_tokens"]
		delete(b, "max_tokens")
	}
	if explicit {
		switch {
		case c.config["provider_type"] == "qwen":
			b["enable_thinking"] = thinking
			delete(b, "reasoning_effort")
		case c.config["provider_type"] == "deepseek" || style["enabled"] == true && style["style"] == "thinking":
			kind := "disabled"
			if thinking {
				kind = "enabled"
			}
			b["thinking"] = M{"type": kind}
		case style["enabled"] == true && style["style"] == "chat_template_kwargs.enable_thinking":
			b["chat_template_kwargs"] = M{"enable_thinking": thinking}
			delete(b, "reasoning_effort")
		case style["enabled"] == true && style["style"] == "reasoning":
			reason := M{"enabled": thinking}
			if v := b["reasoning_effort"]; v != nil {
				reason["effort"] = v
			}
			b["reasoning"] = reason
			delete(b, "reasoning_effort")
		}
	}
	return b, nil
}

func (c connection) complete(ctx context.Context, m M) (*http.Response, error) {
	if c.config["provider_type"] == "github_copilot" || c.config["provider_type"] == "claude_agent" {
		return c.accountChat(ctx, m)
	}
	b, e := c.payload(m)
	if e != nil {
		return nil, e
	}
	path := "/chat/completions"
	responses := c.config["api_type"] == "responses"
	if responses {
		path = "/responses"
	}
	reqCtx, cancel := context.WithCancel(ctx)
	minutes := num(c.config, "first_token_timeout_minutes")
	var timer *time.Timer
	if minutes > 0 {
		timer = time.AfterFunc(time.Duration(max(minutes, 5))*time.Minute, cancel)
	}
	stop := func() {
		if timer != nil {
			timer.Stop()
		}
	}
	closeRequest := func() { stop(); cancel() }
	res, e := c.request(reqCtx, path, b)
	if e != nil {
		closeRequest()
		if ctx.Err() == nil && errors.Is(e, context.Canceled) {
			return nil, errors.New("等待首个令牌超时")
		}
		return nil, e
	}
	upstream := res.Body
	if m["stream"] != true {
		defer closeRequest()
		defer upstream.Close()
		data, e := c.json(upstream)
		if e != nil {
			return nil, e
		}
		if responses {
			data = M{
				"choices": []any{M{"message": M{"role": "assistant", "content": responseText(data)}}},
				"usage":   responseUsage(data),
			}
		}
		choices := list(data["choices"])
		if len(choices) == 0 || str(obj(obj(choices[0])["message"]), "content") == "" {
			return nil, badReply
		}
		res.Header = http.Header{"Content-Type": {"application/json"}}
		res.Body = io.NopCloser(strings.NewReader(encode(data)))
		return res, nil
	}
	reader, writer := io.Pipe()
	res.Header = http.Header{"Content-Type": {"text/event-stream"}}
	res.Body = &providerStream{reader, closeRequest}
	go func() {
		defer closeRequest()
		defer upstream.Close()
		defer writer.Close()
		if err := c.stream(upstream, writer, responses, stop); err != nil {
			fmt.Fprint(writer, "data: {\"error\":{\"message\":\"外部模型响应中断\"}}\n\n")
		}
	}()
	return res, nil
}

type providerStream struct {
	*io.PipeReader
	cancel context.CancelFunc
}

func (p *providerStream) Close() error { p.cancel(); return p.PipeReader.Close() }

func responseUsage(data M) M {
	u := obj(data["usage"])
	v := M{"prompt_tokens": u["input_tokens"], "completion_tokens": u["output_tokens"], "total_tokens": u["total_tokens"]}
	if n := cachedCount(u); n > 0 {
		v["prompt_tokens_details"] = M{"cached_tokens": n}
	}
	return v
}

func responseText(data M) string {
	var text strings.Builder
	for _, item := range list(data["output"]) {
		for _, v := range list(obj(item)["content"]) {
			if p := obj(v); p["type"] == "output_text" {
				text.WriteString(str(p, "text"))
			}
		}
	}
	return text.String()
}

func (c connection) stream(body io.Reader, w io.Writer, responses bool, stop func()) error {
	scan := bufio.NewScanner(body)
	scan.Buffer(make([]byte, 65536), 16<<20)
	finished, received, textReceived := false, false, false
	for scan.Scan() {
		line, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		line = strings.TrimSpace(line)
		if line == "[DONE]" {
			if !responses {
				finished = true
			}
			break
		}
		var chunk M
		if json.Unmarshal([]byte(line), &chunk) != nil || chunk["error"] != nil ||
			c.key != "" && strings.Contains(encode(chunk), c.key) {
			return badReply
		}
		if responses {
			delta := M{}
			choice := M{"delta": delta}
			next := M{"choices": []M{choice}}
			switch chunk["type"] {
			case "response.output_text.delta", "response.refusal.delta":
				delta["content"] = chunk["delta"]
			case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
				delta["reasoning_content"] = chunk["delta"]
			case "response.completed", "response.incomplete":
				data := obj(chunk["response"])
				if !textReceived {
					delta["content"] = responseText(data)
				}
				next["usage"] = responseUsage(data)
				if data["timings"] != nil {
					next["timings"] = data["timings"]
				}
				choice["finish_reason"] = "stop"
				if chunk["type"] == "response.incomplete" {
					choice["finish_reason"] = "length"
				}
				finished = true
			case "error", "response.failed":
				return badReply
			default:
				continue
			}
			textReceived = textReceived || str(delta, "content") != ""
			if textReceived || str(delta, "reasoning_content") != "" {
				received = true
				stop()
			}
			chunk = next
		} else if choices := list(chunk["choices"]); len(choices) > 0 {
			choice := obj(choices[0])
			delta := obj(choice["delta"])
			if str(delta, "content") != "" || str(delta, "reasoning_content") != "" || str(delta, "reasoning") != "" {
				received = true
				stop()
			}
			if str(choice, "finish_reason") != "" {
				finished = true
			}
		}
		if _, e := fmt.Fprintf(w, "data: %s\n\n", encode(chunk)); e != nil {
			return e
		}
		if responses && finished {
			break
		}
	}
	if !finished || !received || scan.Err() != nil {
		return badReply
	}
	_, e := fmt.Fprint(w, "data: [DONE]\n\n")
	return e
}
