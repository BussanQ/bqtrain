package native

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const stdioPrefix = "stdio:bq:"
const mcpVersion = "2025-03-26"

var invalidServer = errors.New("请使用 HTTPS 或回环 HTTP 地址，密钥请填入请求头")
var invalidCommand = errors.New("stdio 需要可信程序的绝对路径和字符串参数列表")
var invalidMCP = errors.New("MCP 服务器响应无效、超限或调用失败")
var varName = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]*$")
var mcpHeaderName = regexp.MustCompile("^[a-zA-Z0-9_-]+$")

func safeEndpoint(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" &&
		(u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()))
}
func safeMCPEndpoint(raw string) bool {
	return raw == "https://huggingface.co/mcp?login" || safeEndpoint(raw)
}
func commandSpec(m M) (M, error) {
	path := str(m, "command")
	args, ok := m["arguments"].([]any)
	if !ok || !filepath.IsAbs(path) || len(args) > 128 || len(encode(m)) > 16384 {
		return nil, invalidCommand
	}
	for _, arg := range args {
		if v, ok := arg.(string); !ok || strings.ContainsRune(v, 0) {
			return nil, invalidCommand
		}
	}
	return M{"command": path, "arguments": args}, nil
}
func parseStdio(raw string) (M, error) {
	b, e := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(raw, stdioPrefix))
	var m M
	if e != nil || json.Unmarshal(b, &m) != nil {
		return nil, invalidCommand
	}
	return commandSpec(m)
}
func checkEndpoint(raw string, h M) (string, error) {
	local := strings.HasPrefix(raw, stdioPrefix)
	for k, v := range h {
		t, ok := v.(string)
		if !ok || strings.ContainsAny(t, "\x00\r\n") || local && !varName.MatchString(k) ||
			!local && !mcpHeaderName.MatchString(k) {
			return "", errors.New("请求头或环境变量格式错误")
		}
	}
	if local {
		m, e := parseStdio(raw)
		return str(m, "command"), e
	}
	if !safeMCPEndpoint(raw) {
		return "", invalidServer
	}
	return "", nil
}

// One initialized session per operation. The caller owns its entire lifetime.
// Neither the executable nor its arguments ever come from model output.
type mcpSession struct {
	ctx                        context.Context
	endpoint, session, version string
	headers                    M
	input                      io.Writer
	scan                       *bufio.Scanner
	cleanup                    func()
	seq                        int
}

func openMCP(ctx context.Context, raw string, h M, legacy bool) (*mcpSession, error) {
	path, e := checkEndpoint(raw, h)
	if e != nil {
		return nil, e
	}
	c := &mcpSession{ctx: ctx, endpoint: raw, headers: h, cleanup: func() {}}
	if path != "" {
		spec, _ := parseStdio(raw)
		args := []string{}
		for _, a := range list(spec["arguments"]) {
			args = append(args, a.(string))
		}
		dir, e := os.MkdirTemp("", "bq-mcp-*")
		if e != nil {
			return nil, e
		}
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "PATH=/usr/bin:/bin"}
		for k, v := range h {
			cmd.Env = append(cmd.Env, k+"="+v.(string))
		}
		prepareMCP(cmd)
		in, e := cmd.StdinPipe()
		if e != nil {
			os.RemoveAll(dir)
			return nil, e
		}
		out, e := cmd.StdoutPipe()
		if e != nil {
			in.Close()
			os.RemoveAll(dir)
			return nil, e
		}
		if e = cmd.Start(); e != nil {
			in.Close()
			out.Close()
			os.RemoveAll(dir)
			return nil, errors.New("无法启动 MCP 程序，请检查路径与执行权限")
		}
		c.input = in
		c.scan = bufio.NewScanner(out)
		c.scan.Buffer(make([]byte, 4096), 2<<20)
		stop := context.AfterFunc(ctx, func() { out.Close(); in.Close() })
		c.cleanup = func() {
			stop()
			in.Close()
			out.Close()
			_ = cmd.Cancel()
			_ = cmd.Wait()
			os.RemoveAll(dir)
		}
	} else if legacy {
		// Old HTTP+SSE servers announce a POST endpoint over a long-lived GET.
		// Never forward stored headers to a different origin from that event.
		res, err := c.http(ctx, "GET", "")
		if err != nil {
			return nil, err
		}
		c.cleanup = func() { res.Body.Close() }
		c.scan = bufio.NewScanner(io.LimitReader(res.Body, 8<<20))
		c.scan.Buffer(make([]byte, 4096), 2<<20)
		if err = c.legacyEndpoint(); err != nil {
			c.cleanup()
			return nil, err
		}
	} else {
		c.cleanup = func() {
			if c.session == "" {
				return
			}
			cleanup, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if res, e := c.http(cleanup, "DELETE", ""); e == nil {
				res.Body.Close()
			}
		}
	}
	init, e := c.rpc(
		"initialize",
		M{
			"protocolVersion": mcpVersion,
			"capabilities": M{
				"extensions": M{"io.modelcontextprotocol/ui": M{"mimeTypes": []string{"text/html;profile=mcp-app"}}},
			},
			"clientInfo": M{"name": "BQTrain", "version": "0.4"},
		},
		false,
	)
	if e == nil {
		c.version = str(init, "protocolVersion")
		if c.version == "" {
			e = invalidMCP
		} else {
			_, e = c.rpc("notifications/initialized", M{}, true)
		}
	}
	if e != nil {
		c.cleanup()
		return nil, e
	}
	return c, nil
}
func (c *mcpSession) http(ctx context.Context, method, body string) (*http.Response, error) {
	r, e := http.NewRequestWithContext(ctx, method, c.endpoint, strings.NewReader(body))
	if e != nil {
		return nil, invalidServer
	}
	for k, v := range c.headers {
		r.Header.Set(k, v.(string))
	}
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("Content-Type", "application/json")
	if c.session != "" {
		r.Header.Set("Mcp-Session-Id", c.session)
	}
	if c.version != "" {
		r.Header.Set("MCP-Protocol-Version", c.version)
	}
	res, e := providerClient.Do(r)
	if e != nil {
		return nil, errors.New("无法连接 MCP 服务器")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		res.Body.Close()
		return nil, fmt.Errorf("MCP HTTP %d", res.StatusCode)
	}
	return res, nil
}
func (c *mcpSession) legacyEndpoint() error {
	base, e := url.Parse(c.endpoint)
	if e != nil {
		return invalidServer
	}
	event := ""
	for i := 0; i < 64 && c.scan.Scan(); i++ {
		line := c.scan.Text()
		if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(line[6:])
		}
		if event == "endpoint" && strings.HasPrefix(line, "data:") {
			dest, e := base.Parse(strings.TrimSpace(line[5:]))
			if e != nil || dest.Host != base.Host || dest.Scheme != base.Scheme || dest.User != nil ||
				dest.Fragment != "" {
				return invalidServer
			}
			c.endpoint = dest.String()
			return nil
		}
	}
	return invalidMCP
}

func (c *mcpSession) rpc(method string, params M, notification bool) (M, error) {
	c.seq++
	req := M{"jsonrpc": "2.0", "method": method, "params": params}
	if !notification {
		req["id"] = c.seq
	}
	scan := c.scan
	var single []byte
	events := scan != nil && c.input == nil
	if c.input != nil {
		if _, e := io.WriteString(c.input, encode(req)+"\n"); e != nil {
			return nil, invalidMCP
		}
	} else {
		res, e := c.http(c.ctx, "POST", encode(req))
		if e != nil {
			return nil, e
		}
		defer res.Body.Close()
		if method == "initialize" {
			c.session = res.Header.Get("Mcp-Session-Id")
		}
		if !notification && !events {
			body := io.LimitReader(res.Body, 2<<20)
			events = strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream")
			if events {
				scan = bufio.NewScanner(body)
				scan.Buffer(make([]byte, 4096), 2<<20)
			} else {
				single, e = io.ReadAll(body)
				if e != nil {
					return nil, invalidMCP
				}
			}
		}
	}
	if notification {
		return nil, nil
	}
	for i := 0; i < 128; i++ {
		b := single
		if scan != nil {
			if !scan.Scan() {
				return nil, invalidMCP
			}
			b = scan.Bytes()
			if events {
				if !bytes.HasPrefix(b, []byte("data:")) {
					continue
				}
				b = b[5:]
			}
		}
		var result M
		if json.Unmarshal(b, &result) != nil || result["jsonrpc"] != "2.0" {
			return nil, invalidMCP
		}
		if result["id"] == nil && scan != nil {
			continue
		}
		if result["id"] != float64(c.seq) || result["error"] != nil || result["result"] == nil {
			return nil, invalidMCP
		}
		for _, value := range c.headers {
			// Do not reflect credentials echoed by a misconfigured service.
			if v := value.(string); len(v) >= 6 && bytes.Contains(b, []byte(strings.TrimPrefix(v, "Bearer "))) {
				return nil, invalidMCP
			}
		}
		return obj(result["result"]), nil
	}
	return nil, invalidMCP
}

var mcpName = regexp.MustCompile("^[a-zA-Z0-9_.-]{1,100}$")

func (c *mcpSession) discover() ([]any, error) {
	found := []any{}
	seen := map[string]bool{}
	params := M{}
	for page := 0; page < 16; page++ {
		result, e := c.rpc("tools/list", params, false)
		if e != nil {
			return nil, e
		}
		items, ok := result["tools"].([]any)
		if !ok {
			return nil, invalidMCP
		}
		for _, v := range items {
			t := obj(v)
			name := str(t, "name")
			if seen[name] || !mcpName.MatchString(name) || len(found) >= 128 ||
				obj(t["inputSchema"])["type"] != "object" ||
				len(encode(t)) > 65536 {
				return nil, invalidMCP
			}
			seen[name] = true
			found = append(found, connectorDefinition(t))
		}
		cursor := str(result, "nextCursor")
		if cursor == "" {
			return found, nil
		}
		params["cursor"] = cursor
	}
	return nil, invalidMCP
}
