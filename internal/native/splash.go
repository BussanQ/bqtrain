package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

func splashPlatform() error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("官方 Splash 需要 Apple M3 或更新芯片及 macOS 26.4+")
	}
	return nil
}
func checkSplashPath(path string) error {
	if e := splashPlatform(); e != nil {
		return e
	}
	st, err := os.Stat(path)
	if err != nil || !filepath.IsAbs(path) || filepath.Base(path) != "splash" || !st.Mode().IsRegular() ||
		st.Mode().Perm()&0111 == 0 {
		return errors.New("未找到可执行的 Splash CLI，请检查绝对路径和执行权限（如 /opt/homebrew/bin/splash）")
	}
	return nil
}

func splashCommand(ctx context.Context, path, home string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = home
	cmd.Env = []string{
		"HOME=" + home, "TMPDIR=" + home, "SPLASH_DATA_DIR=" + join(home, "data"),
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin",
		"HF_HUB_OFFLINE=1", "HF_HUB_DISABLE_TELEMETRY=1",
		"PYTHONNOUSERSITE=1", "PYTHONDONTWRITEBYTECODE=1", "LANG=en_US.UTF-8",
	}
	prepareMCP(cmd)
	cmd.WaitDelay = time.Second
	return cmd
}

func (s *Service) probeSplash(ctx context.Context, path string, auto bool) (string, error) {
	if err := checkSplashPath(path); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	chip, _ := exec.CommandContext(ctx, "/usr/sbin/sysctl", "-n", "machdep.cpu.brand_string").Output()
	osVersion, _ := exec.CommandContext(ctx, "/usr/bin/sw_vers", "-productVersion").Output()
	var gen, major, minor int
	fmt.Sscanf(string(chip), "Apple M%d", &gen)
	fmt.Sscanf(string(osVersion), "%d.%d", &major, &minor)
	if gen < 3 || major < 26 || major == 26 && minor < 4 {
		return "", fmt.Errorf(
			"当前 %s、macOS %s 不兼容或无法检测。Splash 需要 Apple M3 或更新芯片及 macOS 26.4+",
			strings.TrimSpace(string(chip)),
			strings.TrimSpace(string(osVersion)),
		)
	}
	home, err := os.MkdirTemp("", "bq-splash-probe-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(home)
	if err := s.trustedSplash(path, auto); err != nil {
		return "", err
	}
	b, err := splashCommand(ctx, path, home, "--version").Output()
	if err != nil {
		return "", errors.New("Splash 版本检测失败，请检查安装与执行权限")
	}
	return parseSplashVersion(strings.TrimSpace(string(b)))
}

func parseSplashVersion(output string) (string, error) {
	var major, minor, patch int
	n, _ := fmt.Sscanf(output, "Splash %d.%d.%d", &major, &minor, &patch)
	version := fmt.Sprintf("%d.%d.%d", major, minor, patch)
	if n != 3 || output != "Splash "+version || minor < 0 || major < 0 || patch < 0 {
		return "", errors.New("无法识别版本，请使用官方 Splash CLI")
	}
	if major != 1 || minor < 9 || minor == 9 && patch < 1 {
		return "", fmt.Errorf("Splash %s 版本过旧或不兼容，需要 1.9.1 或更新的 1.x", version)
	}
	return version, nil
}

// Header preflight only. Splash's model-check is authoritative for the
// full architecture, quantization, tokenizer, tensor shapes and draft.
func checkSplash(v weight, info, m M) (splashFamily, error) {
	if v.partial || !filepath.IsAbs(v.path) || !slices.Contains([]string{"gguf", "mlx", "safetensors"}, v.format) ||
		v.size <= 0 {
		return splashFamily{}, errors.New("Splash 需要完整的本地 GGUF 文件或 MLX / Safetensors 目录")
	}
	if m["trust_remote_code"] == true || info["model_file"] != nil || m["is_lora"] == true ||
		str(m, "chat_template_override") != "" ||
		len(list(m["llama_extra_args"])) != 0 ||
		str(m, "engram_precision") != "" {
		return splashFamily{}, errors.New("独立 Splash 仅加载原始文本模型，不支持自定义代码、模板、适配器、Engram 或 llama.cpp 参数")
	}
	if m["splash_memory_gib"] != nil {
		n := num(m, "splash_memory_gib")
		if n < 0 || n > 4096 || (m["splash_memory_gib"] != float64(n) && m["splash_memory_gib"] != n) {
			return splashFamily{}, errors.New("Splash Metal 预算应为 0 至 4096 之间的整数 GiB")
		}
	}
	if n := num(m, "max_seq_length"); n > 1048576 {
		return splashFamily{}, errors.New("Splash 上下文不能超过 1048576，具体上限取决于模型")
	}
	if _, ok := m["splash_draft"].(string); m["splash_draft"] != nil && !ok {
		return splashFamily{}, errors.New("草稿路径无效")
	}
	return matchSplash(v, info)
}

func (s *Service) splashTarget(id, q string) (weight, M, error) {
	v, ok := s.checkpoint(id, q)
	if !ok {
		v, ok = s.find(id, q)
	}
	if !ok {
		return weight{}, nil, errors.New("Splash 只接受已下载的本地模型，请补齐 GGUF 文件或主模型目录中的 config.json 和 Safetensors 权重")
	}
	if v.format == "gguf" {
		if v.partial || len(v.parts) == 0 {
			return v, nil, errSplashTarget
		}
		info, e := splashGGUFMetadata(v)
		if e == nil {
			e = checkSplashGGUFTokenizer(info)
		}
		return v, info, e
	}
	if v.format != "mlx" && v.format != "safetensors" {
		return v, nil, errors.New("Splash 需要完整的本地 GGUF 文件或 MLX / Safetensors 目录")
	}
	names := splashNames(v.path)
	if err := checkSplashCheckpoint(v, names); err != nil {
		return v, nil, err
	}
	if !names["config.json"] || len(configAt(join(v.path, "config.json"))) == 0 {
		return v, nil, errors.New("请补齐 Splash 主模型根目录的 config.json")
	}
	info, e := v.metadata()
	if e == nil {
		info["splash_tokenizer_release"], e = s.splashTokenizer(v, names)
	}
	return v, info, e
}

// The on-disk bytes are a scheduling heuristic, not a minimum memory
// requirement. Draft quantization and expert streaming change residency.
// Replace this with Splash's actual Metal budget once the server is ready.
func splashEstimate(v, draft weight, m M) M {
	weights := v.size + draft.size
	budget := int64(num(m, "splash_memory_gib")) << 30
	if budget == 0 {
		budget = weights
	}
	return M{
		"available":          true,
		"weights_bytes":      weights,
		"draft_bytes":        draft.size,
		"drafter_kv_unsized": true,
		"total_bytes":        budget,
	}
}

func (s *Service) loadSplash(ctx context.Context, job *loading, id, q string, m M) (any, error) {
	v, info, err := s.splashTarget(id, q)
	if err != nil {
		return nil, err
	}
	family, err := checkSplash(v, info, m)
	if err != nil {
		return nil, err
	}
	env, err := s.splashEnvironment(ctx, true)
	if err != nil {
		return nil, err
	}
	path := str(env, "splash_path")
	draft, err := s.localDraft(family, str(m, "splash_draft"))
	if err != nil {
		return nil, err
	}
	if draft.path == "" {
		if m["task_local_only"] == true {
			return nil, errors.New("定时任务仅允许已有 DFlash2 草稿，请先主动加载模型")
		}
		draft, err = s.acquireDraft(ctx, job, id, family, str(m, "splash_download"))
		if err != nil {
			return nil, err
		}
		// The CLI setting or the active owner can change during a long transfer.
		current, e := s.splashEnvironment(ctx, true)
		if e != nil {
			return nil, e
		}
		if str(current, "splash_path") != path {
			return nil, errors.New("Splash 路径已变化，请重新加载")
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	srv := newResident(
		id,
		q,
		v,
		info,
		M{
			"disable_vision":   true,
			"max_seq_length":   m["max_seq_length"],
			"_registered":      m["_registered"],
			"_registered_repo": m["_registered_repo"],
		},
	)
	srv.engine = "splash"
	srv.splashAuto = env["splash_auto"] == true
	srv.splashTokenizer = str(info, "splash_tokenizer_release")
	srv.tools = s.cfg.Tools
	srv.alias = "local/" + srv.alias
	srv.dependencies = append(slices.Clone(v.parts), draft.parts...)
	srv.dependencies = append(srv.dependencies, draft.path)
	srv.memoryEstimate = splashEstimate(v, draft, m)
	srv.estimated = int64(num(srv.memoryEstimate, "total_bytes"))
	args := []string{
		"serve", "--model", srv.alias, "--model-dir", v.path, "--draft-model", draft.path,
		"--offline", "--language-only", "--no-webui", "--disable-ane",
		"--idle-release", "off", "--max-cache-disk", "0",
	}
	if n := num(m, "max_seq_length"); n > 0 {
		args = append(args, "--max-context", strconv.Itoa(n))
	}
	if n := num(m, "splash_memory_gib"); n > 0 {
		args = append(args, "--max-memory", strconv.Itoa(n)+"G")
	}
	if n := num(m, "n_parallel"); n > 0 {
		args = append(args, "--max-concurrent-requests", strconv.Itoa(n))
	}
	return s.activate(ctx, job, srv, path, args, v, m)
}

func (srv *server) splashProcess(ctx context.Context, path string, args []string) (*exec.Cmd, func(), error) {
	// macOS sockaddr_un paths fit 103 bytes. A unique 0700 directory and
	// transport per resident prevent bind races and cross-model connection reuse.
	home, err := os.MkdirTemp("/tmp", "bq-splash-")
	if err != nil {
		return nil, nil, err
	}
	socket := join(home, "api.sock")
	cmd := splashCommand(ctx, path, home, append(args, "--host", "unix:"+socket)...)
	cmd.Env = append(cmd.Env, "SPLASH_API_KEY="+srv.key)
	if srv.splashTokenizer != "" {
		cache := join(home, "hub")
		if err := linkSplashTokenizer(cache, srv.splashTokenizer); err != nil {
			os.RemoveAll(home)
			return nil, nil, err
		}
		cmd.Env = append(cmd.Env, "HF_HUB_CACHE="+cache)
	}
	srv.base = "http://localhost"
	srv.client = &http.Client{
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: loopback.CheckRedirect,
	}
	return cmd, func() { srv.client.CloseIdleConnections(); os.RemoveAll(home) }, nil
}

func (srv *server) splashReady(ctx context.Context) bool {
	res, err := srv.do(ctx, "/ready", nil)
	if err != nil {
		return false
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		return false
	}
	res, err = srv.do(ctx, "/v1/models", nil)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var catalog struct{ Data []M }
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&catalog) != nil {
		return false
	}
	for _, model := range catalog.Data {
		if n := num(model, "context_length"); model["id"] == srv.alias && n > 0 && n <= 1048576 &&
			model["vision"] != true {
			srv.ctx = n
			srv.contextEstimated = false
			srv.readSplashBudget(ctx)
			return true
		}
	}
	return false
}

func (srv *server) readSplashBudget(ctx context.Context) {
	res, err := srv.do(ctx, "/status", nil)
	if err != nil {
		return
	}
	defer res.Body.Close()
	var doc M
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&doc) != nil {
		return
	}
	budget := obj(obj(doc["memory_plan"])["budget"])
	if n := num(budget, "hard_budget_bytes"); n > 0 {
		srv.estimated = int64(n)
		if srv.memoryEstimate != nil {
			srv.memoryEstimate["total_bytes"] = int64(n)
		}
	}
}

// Forward only inference fields. The worker's private bearer credential
// never leaves the local process manager.
func (srv *server) splashPayload(body M) (M, error) {
	out := M{"model": srv.alias}
	for _, k := range strings.Fields("messages stream stream_options temperature top_p top_k min_p repetition_penalty presence_penalty frequency_penalty max_tokens max_completion_tokens seed stop response_format enable_thinking reasoning_effort thinking_token_budget chat_template_kwargs tools tool_choice parallel_tool_calls logit_bias n") {
		if body[k] != nil {
			out[k] = body[k]
		}
	}
	if body["modalities"] != nil || body["audio"] != nil {
		return nil, errors.New("独立 Splash 当前只支持文本对话")
	}
	for _, msg := range list(body["messages"]) {
		for _, part := range list(obj(msg)["content"]) {
			switch obj(part)["type"] {
			case "text", "input_text", "output_text":
			default:
				return nil, errors.New("独立 Splash 不支持图片、音频或文件输入，请仅发送文本")
			}
		}
	}
	if !srv.tools && (out["tools"] != nil || out["tool_choice"] != nil) {
		return nil, errors.New("本机推理已禁用工具")
	}
	return out, nil
}

// /ready can report temporary pressure during an internal engine restart.
// Retire only a persistently dead listener or a wedged engine.
func (s *Service) monitorSplash(ctx context.Context, srv *server) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			probe, cancel := context.WithTimeout(ctx, 3*time.Second)
			res, err := srv.do(probe, "/health", nil)
			failed := err != nil
			if err == nil {
				var body M
				if res.StatusCode != 200 {
					_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&body)
				}
				res.Body.Close()
				failed = res.StatusCode != 200 && obj(body["error"])["code"] != "frontend_overloaded"
			}
			cancel()
			if !failed {
				failures = 0
				continue
			}
			failures++
			if failures >= 3 {
				s.mu.Lock()
				if !srv.stopping && ctx.Err() == nil {
					srv.stop()
				}
				s.mu.Unlock()
				s.log("Splash 健康检查连续失败，已回收进程，请重新加载模型")
				return
			}
		}
	}
}
