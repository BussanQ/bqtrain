// Package agentcli builds and runs local clients of the BQTrain inference API.
// Incoming request bodies can only generate previews. Process launch is a
// terminal-only command and always uses argv, never a shell.
package agentcli

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

type Client struct {
	Key      string `json:"id"`
	Name     string `json:"name"`
	Command  string `json:"command"`
	Protocol string `json:"protocol"`
	Docs     string `json:"docs"`
	Delegate bool   `json:"delegate"`
}

var Clients = []Client{
	{"claude", "Claude Code", "claude", "Messages", "https://code.claude.com/docs/en/llm-gateway", true},
	{"codex", "Codex CLI", "codex", "Responses", "https://developers.openai.com/codex/config-reference/", true},
	{
		"vscode",
		"VS Code / Copilot Chat",
		"code",
		"Chat Completions",
		"https://code.visualstudio.com/docs/agent-customization/model-providers",
		false,
	},
	{"dsh", "DeepSeek Harness", "dsh", "Messages", "https://github.com/deepseek-ai/deepseek-harness", false},
	{"opencode", "OpenCode", "opencode", "Chat Completions", "https://opencode.ai/docs/providers/", true},
	{"hermes", "Hermes Agent", "hermes", "Chat Completions", "https://hermes-agent.nousresearch.com/docs/", false},
	{
		"openclaw",
		"OpenClaw",
		"openclaw",
		"Chat Completions",
		"https://docs.openclaw.ai/models/providers/custom-providers",
		false,
	},
	{
		"pi",
		"Pi",
		"pi",
		"Chat Completions",
		"https://github.com/pi0/pi-mono/blob/main/packages/coding-agent/docs/models.md",
		false,
	},
	{"vibe", "Mistral Vibe", "vibe", "Chat Completions", "https://docs.mistral.ai/vibe/code/cli/offline-models", false},
	{"antigravity", "Antigravity CLI", "agy", "Gemini", "https://antigravity.google/docs/cli/reference/", false},
}

type Options struct {
	Agent          string   `json:"agent"`
	Model          string   `json:"model"`
	Variant        string   `json:"variant"`
	Endpoint       string   `json:"server"`
	APIKey         string   `json:"-"`
	Engine         string   `json:"engine"`
	Shell          string   `json:"shell"`
	Context        int      `json:"context"`
	Output         int      `json:"max_tokens"`
	Reasoning      string   `json:"reasoning"`
	Effort         string   `json:"effort"`
	Quantize       bool     `json:"quantize"`
	TensorParallel bool     `json:"tensor_parallel"`
	Serve          bool     `json:"serve"`
	Persist        bool     `json:"persist"`
	Delegate       bool     `json:"subagent"`
	Preview        bool     `json:"preview"`
	Check          bool     `json:"check"`
	Passthrough    []string `json:"args"`
}

func Find(key string) (Client, bool) {
	for _, item := range Clients {
		if item.Key == key {
			return item, true
		}
	}
	return Client{}, false
}
func (c Client) Executable() string {
	full, e := exec.LookPath(c.Command)
	if e != nil || !filepath.IsAbs(full) {
		return ""
	}
	return full
}

func NormalizeEndpoint(raw string) (string, error) {
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery ||
		u.Scheme != "https" &&
			!(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())) ||
		strings.ContainsAny(raw, "\\\x00\r\n") {
		return "", errors.New("服务地址须为回环 HTTP 或受信任的 HTTPS 地址，请勿在地址中粘贴密钥")
	}
	base := strings.TrimRight(u.String(), "/")
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}
	return base, nil
}

func safeText(value string) bool {
	return len(value) < 4096 && strings.IndexFunc(value, unicode.IsControl) < 0
}
func (o Options) Validate() error {
	app, ok := Find(o.Agent)
	if !ok {
		return errors.New("未识别的客户端，请先运行 bqtraind agents")
	}
	if o.Delegate && !app.Delegate {
		return errors.New("该客户端不支持此委派模式")
	}
	if o.Serve && o.Endpoint != "" {
		return errors.New("请选择本地按需启动或已有服务")
	}
	if o.Serve && o.Model == "" {
		return errors.New("按需启动需要指定模型路径或模型仓库")
	}
	if !o.Serve && (o.Quantize || o.TensorParallel || o.Variant != "" || o.Engine != "") {
		return errors.New("加载选项需要启用 --serve")
	}
	if o.Endpoint != "" {
		if _, e := NormalizeEndpoint(o.Endpoint); e != nil {
			return e
		}
	}
	if !slices.Contains([]string{"", "auto", "llama.cpp", "mlx-lm", "mlx-vlm", "transformers"}, o.Engine) {
		return errors.New("不支持的本机引擎")
	}
	if o.Quantize && o.Engine != "mlx-lm" && o.Engine != "transformers" {
		return errors.New("4 位加载请指定 Transformers 或 MLX-LM")
	}
	if o.TensorParallel && o.Engine != "" && o.Engine != "llama.cpp" && o.Engine != "auto" {
		return errors.New("张量并行需要 llama.cpp")
	}
	if !slices.Contains([]string{"", "posix", "powershell", "cmd"}, o.Shell) {
		return errors.New("未知终端类型")
	}
	if o.Context < 0 || o.Context > 4194304 || o.Context != 0 && o.Context < 256 || o.Output < 0 || o.Output > 1<<24 ||
		o.Context != 0 && o.Output >= o.Context {
		return errors.New("请检查上下文和输出长度")
	}
	if !slices.Contains([]string{"", "auto", "on", "off"}, o.Reasoning) ||
		!slices.Contains([]string{"", "minimal", "low", "medium", "high", "xhigh"}, o.Effort) {
		return errors.New("请检查推理设置")
	}
	if !safeText(o.Model) || !safeText(o.Variant) || strings.HasPrefix(o.Model, "-") || len(o.Passthrough) > 128 {
		return errors.New("模型或附加参数无效")
	}
	for _, value := range o.Passthrough {
		if !safeText(value) {
			return errors.New("附加参数无效")
		}
	}
	return nil
}

// Parse keeps native arguments intact after --, including empty arguments.
func Parse(argv []string) (Options, error) {
	var o Options
	if len(argv) == 0 {
		return o, errors.New("用法 bqtraind start <客户端> [--server 地址] [--model 模型] [-- 客户端参数]")
	}
	o.Agent = argv[0]
	for i := 1; i < len(argv); i++ {
		token := argv[i]
		if token == "--" {
			o.Passthrough = append(o.Passthrough, argv[i+1:]...)
			break
		}
		switch token {
		case "--serve":
			o.Serve = true
			continue
		case "--no-serve":
			o.Serve = false
			continue
		case "--persist":
			o.Persist = true
			continue
		case "--no-persist":
			o.Persist = false
			continue
		case "--as-subagent":
			o.Delegate = true
			continue
		case "--no-launch", "--dry-run":
			o.Preview = true
			continue
		case "--launch":
			o.Preview = false
			continue
		case "--check", "--check-tools":
			o.Check = true
			continue
		case "--load-in-4bit":
			o.Quantize = true
			continue
		case "--no-load-in-4bit":
			o.Quantize = false
			continue
		case "--tensor-parallel":
			o.TensorParallel = true
			continue
		case "--no-tensor-parallel":
			o.TensorParallel = false
			continue
		}
		key, value, eq := strings.Cut(token, "=")
		if !slices.Contains(
			[]string{
				"--server",
				"--model",
				"--gguf-variant",
				"--api-key",
				"--context-length",
				"--max-seq-length",
				"--max-tokens",
				"--reasoning",
				"--reasoning-effort",
				"--engine",
			},
			key,
		) {
			o.Passthrough = append(o.Passthrough, token)
			continue
		}
		if !eq {
			i++
			if i == len(argv) || strings.HasPrefix(argv[i], "--") {
				return o, fmt.Errorf("%s 需要值", key)
			}
			value = argv[i]
		}
		if value == "" {
			return o, fmt.Errorf("%s 不能为空", key)
		}
		switch key {
		case "--model":
			o.Model = value
		case "--server":
			o.Endpoint = value
		case "--api-key":
			o.APIKey = value
		case "--gguf-variant":
			o.Variant = value
		case "--engine":
			o.Engine = value
		case "--reasoning":
			o.Reasoning = value
		case "--reasoning-effort":
			o.Effort = value
		default:
			n, e := strconv.Atoi(value)
			if e != nil || n <= 0 {
				return o, fmt.Errorf("%s 需要正整数", key)
			}
			if key == "--max-tokens" {
				o.Output = n
			} else {
				o.Context = n
			}
		}
	}
	return o, o.Validate()
}

func (o Options) Args() []string {
	out := []string{"start", o.Agent}
	for _, p := range [][2]string{{"--server", o.Endpoint}, {"--model", o.Model}, {"--gguf-variant", o.Variant}, {"--engine", o.Engine}, {"--reasoning", o.Reasoning}, {"--reasoning-effort", o.Effort}} {
		if p[1] != "" {
			out = append(out, p[0], p[1])
		}
	}
	if o.Context > 0 {
		out = append(out, "--context-length", strconv.Itoa(o.Context))
	}
	if o.Output > 0 {
		out = append(out, "--max-tokens", strconv.Itoa(o.Output))
	}
	for _, pair := range []struct {
		enabled bool
		flag    string
	}{
		{o.Serve, "--serve"}, {o.Quantize, "--load-in-4bit"}, {o.TensorParallel, "--tensor-parallel"}, {o.Persist, "--persist"}, {o.Delegate, "--as-subagent"}, {o.Preview, "--no-launch"}, {o.Check, "--check"},
	} {
		if pair.enabled {
			out = append(out, pair.flag)
		}
	}
	if len(o.Passthrough) > 0 {
		out = append(out, "--")
		out = append(out, o.Passthrough...)
	}
	return out
}

func shellArg(value, shell string) (string, error) {
	if value != "" && strings.IndexFunc(value, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-_./:@", r)
	}) < 0 {
		return value, nil
	}
	switch shell {
	case "cmd":
		if strings.ContainsAny(value, "\"%!\r\n") {
			return "", errors.New("此参数需要 PowerShell 或 POSIX 终端")
		}
		return "\"" + value + strings.Repeat("\\", len(value)-len(strings.TrimRight(value, "\\"))) + "\"", nil
	case "powershell":
		return "'" + strings.ReplaceAll(value, "'", "''") + "'", nil
	default:
		return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'", nil
	}
}
func (o Options) Command(binary string) (string, error) {
	if err := o.Validate(); err != nil {
		return "", err
	}
	parts := []string{}
	for _, arg := range append([]string{binary}, o.Args()...) {
		value, err := shellArg(arg, o.Shell)
		if err != nil {
			return "", err
		}
		parts = append(parts, value)
	}
	if o.Shell == "powershell" && strings.HasPrefix(parts[0], "'") {
		parts = append([]string{"&"}, parts...)
	}
	return strings.Join(parts, " "), nil
}
