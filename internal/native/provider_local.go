package native

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Read once on startup. Neither a positive environment value nor an old
// preference can override a denial. Never modify the legacy settings row.
func (s *Service) allowClaudeProvider() bool {
	if raw := strings.TrimSpace(os.Getenv("BQTRAIN_CLAUDE_CODE")); raw != "" {
		if allowed, err := strconv.ParseBool(raw); err != nil || !allowed {
			return false
		}
	}
	var raw string
	err := s.db.QueryRow("SELECT value_json FROM app_settings WHERE key='bq_developer'").Scan(&raw)
	if err == sql.ErrNoRows {
		return true
	}
	var legacy M
	if err != nil || json.Unmarshal([]byte(raw), &legacy) != nil || legacy == nil {
		return false
	}
	allowed, present := legacy["claude_enabled"]
	return !present || allowed == true
}

func claudeExecutable() (string, error) {
	exe, e := exec.LookPath("claude")
	if e != nil || !filepath.IsAbs(exe) {
		return "", errors.New("请安装并在终端登录 Claude Code，再打开 BQTrain")
	}
	return exe, nil
}

var claudeAliases = []string{"sonnet", "opus", "haiku", "default", "sonnet[1m]", "opus[1m]", "fable"}
var claudeID = regexp.MustCompile(`^claude-[A-Za-z0-9][A-Za-z0-9.-]{0,99}(\[1m\])?$`)

func validClaudeModel(id string) bool {
	for _, v := range claudeAliases {
		if id == v {
			return true
		}
	}
	return claudeID.MatchString(id) && !strings.Contains(id, "..")
}
func claudeModels() ([]any, error) {
	if _, e := claudeExecutable(); e != nil {
		return nil, e
	}
	out := make([]any, 0, len(claudeAliases))
	for _, id := range claudeAliases {
		out = append(out, M{"id": id, "name": "Claude " + id})
	}
	return out, nil
}

func claudeLimit(cfg, m M) int {
	limit := 0
	for _, n := range []int{num(cfg, "max_output_tokens"), num(m, "max_tokens"), num(m, "max_completion_tokens")} {
		if n > 0 && (limit == 0 || n < limit) {
			limit = min(n, 128000)
		}
	}
	return limit
}

func localClaude(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	exe, e := claudeExecutable()
	if e != nil {
		return nil, e
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	// Allow the CLI's interactive account only. Do not inherit provider tokens,
	// API key helpers, hooks or workspace settings.
	for _, k := range []string{"PATH", "HOME", "USERPROFILE", "SystemRoot", "APPDATA", "LOCALAPPDATA", "LANG", "SSL_CERT_FILE", "SSL_CERT_DIR", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY"} {
		if v := os.Getenv(k); v != "" {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Env = append(cmd.Env, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1")
	prepareMCP(cmd)
	return cmd, nil
}

// Keep the status JSON (which can contain an email and organization) in
// process, and return only the authentication state and a known method.
func checkClaude(parent context.Context) (M, error) {
	if _, e := claudeExecutable(); e != nil {
		return M{"installed": false, "checked": false}, nil
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	dir, e := os.MkdirTemp("", "bq-claude-status-*")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(dir)
	cmd, e := localClaude(ctx, dir, "--setting-sources", "", "auth", "status")
	if e != nil {
		return nil, e
	}
	failed := errors.New("无法检查 Claude Code，请更新客户端后在终端运行 claude auth status")
	pipe, e := cmd.StdoutPipe()
	if e != nil || cmd.Start() != nil {
		return nil, failed
	}
	raw, e := io.ReadAll(io.LimitReader(pipe, (64<<10)+1))
	if e != nil || len(raw) > 64<<10 {
		_ = pipe.Close()
		_ = cmd.Cancel()
		_ = cmd.Wait()
		return nil, failed
	}
	err := cmd.Wait()
	var status struct {
		Login  *bool  `json:"loggedIn"`
		Method string `json:"authMethod"`
	}
	if ctx.Err() != nil || json.Unmarshal(raw, &status) != nil || status.Login == nil {
		return nil, failed
	}
	var ex *exec.ExitError
	if err != nil && (*status.Login || !errors.As(err, &ex) || ex.ExitCode() != 1) {
		return nil, failed
	}
	switch status.Method {
	case "none", "claude.ai", "oauth_token", "api_key", "api_key_helper", "third_party":
	default:
		status.Method = ""
	}
	return M{"installed": true, "checked": true, "signed_in": *status.Login, "method": status.Method}, nil
}
func claudeReply(ctx context.Context, model, prompt string, limit int, emit func(string) error) error {
	if !validClaudeModel(model) {
		return noAccess
	}
	dir, e := os.MkdirTemp("", "bq-claude-*")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	cmd, e := localClaude(
		ctx,
		dir,
		"--print",
		"--output-format",
		"stream-json",
		"--verbose",
		"--include-partial-messages",
		"--no-session-persistence",
		"--strict-mcp-config",
		"--mcp-config",
		`{"mcpServers":{}}`,
		"--tools",
		"",
		"--setting-sources",
		"",
		"--model",
		model,
	)
	if e != nil {
		return e
	}
	cmd.Stdin = strings.NewReader(prompt)
	if limit > 0 {
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_MAX_OUTPUT_TOKENS="+strconv.Itoa(limit))
	}
	pipe, e := cmd.StdoutPipe()
	if e != nil {
		return e
	}
	if e = cmd.Start(); e != nil {
		return errors.New("Claude Code 启动失败")
	}
	failure := func() error {
		pipe.Close()
		_ = cmd.Cancel()
		_ = cmd.Wait()
		return errors.New("Claude Code 请求未完成，请检查终端登录和模型权限")
	}
	scan := bufio.NewScanner(io.LimitReader(pipe, 32<<20))
	scan.Buffer(make([]byte, 65536), 4<<20)
	sent, completed := false, false
	for scan.Scan() {
		var data M
		if json.Unmarshal(scan.Bytes(), &data) != nil {
			return failure()
		}
		switch data["type"] {
		case "stream_event":
			event := obj(data["event"])
			delta := obj(event["delta"])
			if event["type"] == "content_block_delta" && delta["type"] == "text_delta" {
				if emit(str(delta, "text")) != nil {
					return failure()
				}
				sent = true
			}
		case "result":
			if data["is_error"] == true || data["subtype"] != "success" {
				return failure()
			}
			if !sent {
				text := str(data, "result")
				if text == "" || emit(text) != nil {
					return failure()
				}
			}
			completed = true
		}
	}
	if scan.Err() != nil || !completed {
		return failure()
	}
	if e = cmd.Wait(); e != nil {
		return errors.New("Claude Code 未正常结束")
	}
	return nil
}

func providerPrompt(m M) (string, error) {
	var out strings.Builder
	for _, raw := range list(m["messages"]) {
		msg := obj(raw)
		switch msg["role"] {
		case "system", "user", "assistant", "developer":
		default:
			return "", unsupportedTools
		}
		out.WriteString(str(msg, "role") + "\n")
		if text, ok := msg["content"].(string); ok {
			out.WriteString(text)
		} else {
			for _, v := range list(msg["content"]) {
				if obj(v)["type"] != "text" {
					return "", errors.New("该本地客户端目前只接收文本")
				}
				out.WriteString(str(obj(v), "text"))
			}
		}
		out.WriteString("\n\n")
	}
	if out.Len() == 0 || out.Len() > 2<<20 {
		return "", errors.New("请检查消息内容和长度")
	}
	return out.String(), nil
}

func (c connection) accountChat(ctx context.Context, m M) (*http.Response, error) {
	model := str(m, "model")
	if c.service == nil || !c.service.owner() || location(ctx).Remote || !providerOffers(c.config, model) ||
		c.config["is_enabled"] != true {
		return nil, noAccess
	}
	text, e := providerPrompt(m)
	if e != nil {
		return nil, e
	}
	ctx, release := c.service.agentContext(ctx, "provider:"+str(c.config, "id"))
	current, e := providerByID(c.service.db, str(c.config, "id"))
	if e != nil || current["updated_at"] != c.config["updated_at"] {
		release()
		return nil, noAccess
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	finish := func() { cancel(); release() }
	invoke := func(emit func(string) error) error {
		if c.config["provider_type"] == "github_copilot" {
			if c.key == "" {
				return signInRequired
			}
			return c.copilotReply(ctx, model, text, emit)
		}
		if c.config["provider_type"] != "claude_agent" || !c.service.claudeAllowed ||
			!validClaudeModel(model) {
			return noAccess
		}
		return claudeReply(ctx, model, text, claudeLimit(c.config, m), emit)
	}
	if m["stream"] != true {
		defer finish()
		var out bytes.Buffer
		e = invoke(func(s string) error {
			if out.Len()+len(s) > 16<<20 {
				return badReply
			}
			_, e := out.WriteString(s)
			return e
		})
		if e != nil {
			return nil, e
		}
		if out.Len() == 0 || c.key != "" && strings.Contains(out.String(), c.key) {
			return nil, badReply
		}
		result := M{"choices": []M{{"message": M{"role": "assistant", "content": out.String()}, "finish_reason": "stop"}}}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(encode(result))),
		}, nil
	}
	rd, wr := io.Pipe()
	go func() {
		defer finish()
		defer wr.Close()
		e := invoke(func(text string) error {
			if c.key != "" && strings.Contains(text, c.key) {
				return badReply
			}
			_, err := fmt.Fprint(wr, "data: "+encode(M{"choices": []M{{"index": 0, "delta": M{"content": text}}}})+"\n\n")
			return err
		})
		if e != nil {
			fmt.Fprint(wr, "data: "+encode(M{"error": M{"message": e.Error()}})+"\n\n")
			return
		}
		fmt.Fprint(wr, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}()
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       &providerStream{rd, finish},
	}, nil
}
