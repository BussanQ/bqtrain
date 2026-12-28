package native

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"

	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"bqtrain/internal/agentcli"
	"bqtrain/internal/hostenv"
)

// A CLI-managed model lives in an independent, temporary service. It shares
// the selected runtimes and cache, never owner sessions, key records, jobs,
// MCP servers, tools, chat history or the desktop's SQLite connection.
func StartClientModel(
	ctx context.Context,
	root string,
	opt agentcli.Options,
	log func(string),
) (agentcli.Target, func(), error) {
	var target agentcli.Target
	if e := opt.Validate(); e != nil {
		return target, nil, e
	}
	cfg, e := hostenv.Load(root)
	if e != nil {
		return target, nil, e
	}
	if cfg.Python == "" {
		cfg.Python = hostenv.Interpreter(root, cfg)
	}
	if cfg.LlamaDir == "" {
		cfg.LlamaDir, _ = hostenv.LlamaDir(root, cfg)
	}
	if cfg.CacheDir == "" && !cfg.ShareHub {
		cfg.CacheDir = join(root, "huggingface", "hub")
	}
	temp, e := os.MkdirTemp("", "bqtrain-inference-*")
	if e != nil {
		return target, nil, e
	}
	if cfg.CacheDir != "" {
		if e = os.MkdirAll(cfg.CacheDir, 0700); e != nil {
			os.RemoveAll(temp)
			return target, nil, e
		}
	}
	service, e := New(ctx, temp, cfg, log)
	if e != nil {
		os.RemoveAll(temp)
		return target, nil, e
	}
	closeAll := func() { service.Close(); _ = os.RemoveAll(temp) }
	success := false
	defer func() {
		if !success {
			closeAll()
		}
	}()
	if path := join(root, "mlx", "bin", "python"); os.Getenv("BQTRAIN_MLX_PYTHON") == "" {
		if st, e := os.Stat(path); e == nil && st.Mode().IsRegular() {
			if e = service.set("bq_runtime", M{"python": path}); e != nil {
				return target, nil, e
			}
		}
	}
	id := opt.Model
	if !filepath.IsAbs(id) {
		if _, e := os.Stat(id); e == nil {
			if id, e = filepath.Abs(id); e != nil {
				return target, nil, e
			}
		}
	}
	args := M{
		"model_path":      id,
		"gguf_variant":    opt.Variant,
		"tensor_parallel": opt.TensorParallel,
		"idle_seconds":    float64(0),
	}
	if opt.Engine != "" && opt.Engine != "auto" {
		args["engine"] = opt.Engine
	}
	if opt.Quantize {
		args["text_precision"] = "int4"
	}
	if opt.Context > 0 {
		args["max_seq_length"] = float64(opt.Context)
	}
	req, e := http.NewRequestWithContext(ctx, "POST", "http://127.0.0.1/api/inference/load", nil)
	if e != nil {
		return target, nil, e
	}
	if _, e = service.inference(nil, req, "inference/load", args); e != nil {
		return target, nil, e
	}
	key, e := service.startAPI(0)
	if e != nil {
		return target, nil, e
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	if len(service.models) != 1 || service.models[0].stopping || service.public == nil {
		return target, nil, errors.New("没有可用的本机推理模型")
	}
	srv := service.models[0]
	target = agentcli.Target{
		Base:    "http://" + service.public.Addr + "/v1",
		Model:   srv.publicID(),
		Context: srv.ctx,
		Key:     key,
	}
	success = true
	return target, closeAll, nil
}

func clientBinary() string {
	binary := "bqtraind"
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if exe, e := os.Executable(); e == nil {
		peer := filepath.Join(filepath.Dir(exe), binary)
		if st, e := os.Stat(peer); e == nil && st.Mode().IsRegular() {
			return peer
		}
	}
	return binary
}
func (s *Service) clientSettings(r *http.Request, m M) (any, error) {
	if !s.owner() || s.member != nil || location(r.Context()).Remote {
		return nil, noAccess
	}
	switch r.Method {
	case "GET":
		installed := M{}
		for _, app := range agentcli.Clients {
			if exe := app.Executable(); exe != "" {
				installed[app.Key] = exe
			}
		}
		addr := ""
		models := []M{}
		aliases := obj(s.get("bq_model_aliases", nil))
		names := map[string]bool{}
		add := func(id, repo string, n int, loaded, tools bool, pid int) {
			if names[id] {
				return
			}
			names[id] = true
			name := str(aliases, id)
			if name == "" {
				name = id
			}
			models = append(
				models,
				M{"id": id, "model": name, "repo": repo, "context": n, "loaded": loaded, "tools": tools, "pid": pid},
			)
		}
		s.mu.Lock()
		if s.public != nil {
			addr = "http://" + s.public.Addr + "/v1"
		}
		for _, v := range s.models {
			if !v.stopping {
				add(v.publicID(), v.repo, v.ctx, true, v.tools, v.pid)
			}
		}
		s.mu.Unlock()
		for id, item := range s.apiSwitches() {
			add(id, str(obj(item), "repo"), num(obj(item), "context"), false, false, 0)
		}
		files := []M{}
		for _, v := range s.inventory() {
			if v.partial || !slices.Contains([]string{"gguf", "mlx", "safetensors", "adapter"}, v.format) ||
				companion(v.path) != "" {
				continue
			}
			label := v.repo
			if label == "" {
				label = filepath.Base(v.path)
			}
			files = append(files, M{"name": label, "path": v.path, "format": v.format, "variant": v.q, "bytes": v.size})
		}
		return M{
			"clients":   agentcli.Clients,
			"installed": installed,
			"server":    addr,
			"models":    models,
			"files":     files,
			"platform":  runtime.GOOS,
			"binary":    clientBinary(),
		}, nil
	case "POST":
		var opt agentcli.Options
		if json.Unmarshal([]byte(encode(m)), &opt) != nil || m["api_key"] != nil {
			return nil, errors.New("客户端配置无效，请勿在命令模板中包含密钥")
		}
		for _, v := range opt.Passthrough {
			if strings.Contains(strings.ToLower(v), "api-key") || strings.Contains(strings.ToLower(v), "api_key") {
				return nil, errors.New("请通过环境变量传入密钥")
			}
		}
		command, e := opt.Command(clientBinary())
		if e != nil {
			return nil, e
		}
		profile, e := opt.PreviewProfile()
		if e != nil {
			return nil, e
		}
		opt.Check, opt.Preview, opt.Passthrough = true, false, nil
		check, e := opt.Command(clientBinary())
		if e != nil {
			return nil, e
		}
		return M{"command": command, "check": check, "profile": profile}, nil
	}
	return nil, pass
}
