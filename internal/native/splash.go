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

// Only an explicit owner setting selects a trusted launcher. Never search a
// model directory, inherit Hub credentials or rely on a running Splash app.
func (s *Service) splashPath() string { return str(obj(s.get("bq_runtime", nil)), "splash") }

func checkSplashPath(path string) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("官方 Splash 需要 Apple M3 或更新芯片及 macOS 26.4+")
	}
	st, err := os.Stat(path)
	if err != nil || !filepath.IsAbs(path) || filepath.Base(path) != "splash" || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
		return errors.New("请在设置 → 推理与资源中指定可信的 Splash CLI 绝对路径（如 /opt/homebrew/bin/splash）")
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

func probeSplash(ctx context.Context, path string) (string, error) {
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
		return "", errors.New("官方 Splash 需要 Apple M3 或更新芯片及 macOS 26.4+")
	}
	home, err := os.MkdirTemp("", "bq-splash-probe-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(home)
	b, err := splashCommand(ctx, path, home, "--version").Output()
	var patch int
	if n, _ := fmt.Sscanf(string(b), "Splash %d.%d.%d", &major, &minor, &patch); err != nil || n != 3 || major != 1 || minor < 9 || minor == 9 && patch < 1 {
		return "", errors.New("需要官方 Splash CLI 1.9.1 或更新的 1.x 版本，请检查路径与安装")
	}
	return fmt.Sprintf("%d.%d.%d", major, minor, patch), nil
}

// Header preflight only. Splash's model-check is authoritative for the
// full architecture, quantization, tokenizer, tensor shapes and draft.
func splashFamily(v weight, info M) bool {
	arch := str(info, "general.architecture")
	if v.format != "gguf" {
		cfg := configAt(join(v.path, "config.json"))
		text := obj(cfg["text_config"])
		if len(text) == 0 {
			text = cfg
		}
		arch = str(text, "model_type")
	}
	width, layers := num(info, "embedding_length"), num(info, "block_count")
	if v.format == "gguf" {
		// GGUF block_count includes MTP layers that Splash skips.
		layers -= num(info, "nextn_predict_layers")
	}
	switch arch {
	case "qwen35", "qwen3_5_text":
		return width == 5120 && layers == 64
	case "qwen35moe", "qwen3_5_moe_text":
		return width == 2048 && layers == 40 || width == 3072 && layers == 48
	case "qwen4exp", "qwen4_exp_text", "qwen4_moe_text":
		return width == 2560 && layers == 48 || width == 2048 && layers == 40
	case "flint":
		return width == 2048 && layers == 49
	case "inkling2", "inkling2_loop", "inkling2_loop_text":
		return width == 2304 && (layers == 24 || layers == 48)
	case "muse-glimmer", "muse_glimmer_text":
		return width == 6656 && layers == 52
	}
	return false
}

func checkSplash(v weight, info, m M) (weight, error) {
	if v.partial || !filepath.IsAbs(v.path) || !slices.Contains([]string{"gguf", "mlx", "safetensors"}, v.format) || v.size <= 0 {
		return weight{}, errors.New("Splash 需要完整的本地 GGUF 文件或 MLX / Safetensors 目录")
	}
	if m["trust_remote_code"] == true || info["model_file"] != nil || m["is_lora"] == true || str(m, "chat_template_override") != "" || len(list(m["llama_extra_args"])) != 0 || str(m, "engram_precision") != "" {
		return weight{}, errors.New("独立 Splash 仅加载原始文本模型，不支持自定义代码、模板、适配器、Engram 或 llama.cpp 参数")
	}
	if !splashFamily(v, info) {
		return weight{}, errors.New("Splash 不支持此模型结构，请检查目标模型系列与尺寸（例如 Qwen3.8-27B）")
	}
	if m["splash_memory_gib"] != nil {
		n := num(m, "splash_memory_gib")
		if n < 0 || n > 4096 || (m["splash_memory_gib"] != float64(n) && m["splash_memory_gib"] != n) {
			return weight{}, errors.New("Splash Metal 预算应为 0 至 4096 之间的整数 GiB")
		}
	}
	if n := num(m, "max_seq_length"); n > 1048576 {
		return weight{}, errors.New("Splash 上下文不能超过 1048576，具体上限取决于模型")
	}
	dir := str(m, "splash_draft")
	if !filepath.IsAbs(dir) {
		return weight{}, errors.New("请指定此模型配套的本地 DFlash2 草稿目录绝对路径")
	}
	draft, ok := checkpointWeight(dir, "custom", "", "")
	cfg := configAt(join(dir, "config.json"))
	if !ok || draft.partial || (draft.format != "safetensors" && draft.format != "mlx") ||
		cfg["model_file"] != nil || !slices.Contains(list(cfg["architectures"]), any("DFlash2DraftModel")) ||
		num(cfg, "hidden_size") != num(info, "embedding_length") {
		return weight{}, errors.New("DFlash2 草稿缺失、分片不完整或与目标模型不匹配，请检查 config.json 和 Safetensors 权重")
	}
	// Qwen4 drafts can omit num_target_layers. Inkling visits a
	// subset of its layers repeatedly, giving 48 target layer visits.
	layers := num(info, "block_count") - num(info, "nextn_predict_layers")
	if num(info, "embedding_length") == 2304 {
		layers = 48
	}
	if cfg["num_target_layers"] != nil && num(cfg, "num_target_layers") != layers {
		return weight{}, errors.New("DFlash2 的目标层数与所选模型不匹配")
	}
	return draft, nil
}

func (s *Service) splashTarget(id, q string) (weight, M, error) {
	v, ok := s.checkpoint(id, q)
	if !ok {
		v, ok = s.find(id, q)
	}
	if !ok {
		return weight{}, nil, errors.New("Splash 只接受已下载的本地模型，请先在模型库选择完整权重")
	}
	if v.format == "gguf" {
		info, e := readBaseGGUF(v.path)
		return v, info, e
	}
	info, e := v.metadata()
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
	return M{"available": true, "weights_bytes": weights, "total_bytes": budget}
}

func (s *Service) loadSplash(ctx context.Context, job *loading, id, q string, m M) (any, error) {
	v, info, err := s.splashTarget(id, q)
	if err != nil {
		return nil, err
	}
	draft, err := checkSplash(v, info, m)
	if err != nil {
		return nil, err
	}
	path := s.splashPath()
	if _, err = probeSplash(ctx, path); err != nil {
		return nil, err
	}
	srv := newResident(id, q, v, info, M{"disable_vision": true, "max_seq_length": m["max_seq_length"]})
	srv.engine = "splash"
	srv.tools = s.cfg.Tools
	srv.alias = "local/" + srv.alias
	srv.dependencies = append(slices.Clone(v.parts), draft.parts...)
	srv.dependencies = append(srv.dependencies, draft.path)
	srv.estimated = int64(num(splashEstimate(v, draft, m), "total_bytes"))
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
	srv.base = "http://localhost"
	srv.client = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}, IdleConnTimeout: 30 * time.Second}, CheckRedirect: loopback.CheckRedirect}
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
		if n := num(model, "context_length"); model["id"] == srv.alias && n > 0 && n <= 1048576 && model["vision"] != true {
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
	}
}

// Forward only inference fields. The Studio transport cannot address this
// private socket and must never receive the worker's bearer credential.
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
