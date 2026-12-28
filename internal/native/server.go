package native

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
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

	"bqtrain/internal/engines"
	"bqtrain/internal/hostenv"

	"github.com/shirou/gopsutil/v4/mem"
)

type server struct {
	instance                                 string // load identity, distinct from the OS pid and the private inference key
	apiLoaded                                bool
	privateHelper                            bool
	slots                                    *slotSession
	memoryEstimate                           M
	idleAfter                                *time.Duration
	adapters                                 []residentAdapter
	adapterVersion                           string
	managed                                  *managedPlan
	repo                                     string
	textOptions                              M
	compute                                  *computePool
	splashAuto                               bool
	splashTokenizer                          string
	client                                   *http.Client
	vision                                   bool
	name                                     string
	engine, format                           string
	estimated                                int64
	lastUsed                                 time.Time // protected by Service.mu
	stopping                                 bool
	contextEstimated                         bool
	external                                 *connection
	tools                                    bool
	dependencies                             []string
	id, q, file, proj, ple, base, key, alias string
	ctx                                      int
	pid                                      int
	cancel                                   context.CancelFunc
	done                                     chan struct{}
}

type loading struct {
	id, request string
	cancel      context.CancelFunc
	progress    M
}

type generation struct {
	srv    *server
	cancel context.CancelFunc
}

func sidecar(path, kind string) string {
	dir := filepath.Dir(path)
	dirs := []string{dir}
	if strings.Contains(filepath.ToSlash(dir), "/snapshots/") && !revision.MatchString(filepath.Base(dir)) {
		dirs = append(dirs, filepath.Dir(dir))
	}
	for _, base := range dirs {
		for _, sub := range []string{"", "MTP", "mtp"} {
			entries, _ := os.ReadDir(join(base, sub))
			for _, f := range entries {
				if !f.IsDir() && gguf(f.Name()) && companion(f.Name()) == kind {
					return join(base, sub, f.Name())
				}
			}
		}
	}
	return ""
}

func randomID() string { var b [24]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }

func (srv *server) uses(file string) bool {
	return file == srv.file || file == srv.proj || file == srv.ple || slices.Contains(srv.dependencies, file)
}

func (srv *server) matches(id string) bool {
	return id == srv.id || id == srv.id+":"+srv.q || id == srv.file || id == srv.alias
}

func (srv *server) row() M {
	return M{
		"id":             srv.id,
		"object":         "model",
		"display_name":   srv.displayName(),
		"quant":          srv.q,
		"loaded":         true,
		"task":           "text-generation",
		"context_length": srv.ctx,
		"is_gguf":        srv.format == "gguf",
		"engine":         srv.engine, "model_format": srv.format, "context_estimated": srv.contextEstimated,
		"estimated_bytes": srv.estimated,
		"pid":             srv.pid,
		"capabilities":    M{"vision": srv.vision, "tools": srv.tools},
	}
}

func (s *Service) resident(id string) *server {
	for _, srv := range s.models {
		if !srv.stopping && (srv.matches(id) || id == "") {
			return srv
		}
	}
	return nil
}

func (s *Service) inference(w http.ResponseWriter, r *http.Request, p string, m M) (any, error) {
	if p != "inference/load" || m["remember_launch"] != true || s.member != nil || !s.owner() ||
		location(r.Context()).Remote {
		return s.inferenceRequest(w, r, p, m)
	}
	model := str(m, "model_path")
	if q := str(m, "gguf_variant"); q != "" {
		model += ":" + q
	}
	tuning := launchTuning(m)
	answer, e := s.inferenceRequest(w, r, p, m)
	if e == nil && obj(answer)["status"] == "loaded" {
		s.rememberLaunch(model, tuning)
	}
	return answer, e
}

func (s *Service) inferenceRequest(w http.ResponseWriter, r *http.Request, p string, m M) (any, error) {
	if strings.HasPrefix(p, "inference/chat-runs") || p == "inference/chat/completions" || p == "/v1/chat/completions" ||
		p == "inference/chat/count_tokens" ||
		p == "inference/cancel" ||
		p == "inference/active-generations" {
		return s.chat(w, r, p, m)
	}
	if strings.HasPrefix(p, "picker/chat-template/") {
		m["engine"] = r.URL.Query().Get("engine")
		m["model_path"] = strings.TrimPrefix(p, "picker/chat-template/")
		m["gguf_variant"] = r.URL.Query().Get("gguf_variant")
		p = "picker/chat-template"
	}
	id, q := str(m, "model_path"), str(m, "gguf_variant")
	switch p {
	case "inference/adapters":
		return s.adapterSettings(r, m)
	case "inference/mlx-features":
		return s.mlxFeatures(r, m)
	case "inference/npu-models":
		return s.npuModels(r)
	case "inference/tool-confirm", "inference/tool-approval-status":
		if strings.HasPrefix(str(m, "approval_id"), "bqa-") {
			if r.Method != "POST" {
				return nil, noAccess
			}
			client := location(r.Context())
			return s.confirmToolSession(r.Context(), p, m, client.Desktop && !client.Remote)
		}
		// A desktop approval applies to one call. Never upgrade an approval
		// into unrestricted session-wide access.
		if m["permission_mode"] != nil || m["bypass_permissions"] == true {
			return nil, errors.New("请逐次允许或拒绝工具调用")
		}
		return nil, pass
	case "picker/capacity":
		if r.Method != "GET" || s.member != nil || !s.owner() {
			return nil, noAccess
		}
		capacity := s.pickerCapacity()
		cached := []string{}
		seen := map[string]bool{}
		for _, w := range s.inventory() {
			if !w.partial && w.repo != "" && !seen[w.repo] {
				cached = append(cached, w.repo)
				seen[w.repo] = true
			}
		}
		capacity["cached"] = cached
		return capacity, nil
	case "inference/models", "inference/loaded-models", "/v1/models":
		picker := p == "inference/models" && r.URL.Query().Get("picker") == "true" && s.member == nil
		s.mu.Lock()
		rows := []M{}
		included := map[string]bool{}
		for i, srv := range s.models {
			row := srv.row()
			row["primary"] = i == 0
			if picker {
				row["repo_id"] = srv.repo
				row["memory"] = srv.memoryEstimate
			}
			rows = append(rows, row)
			included[srv.file] = true
		}
		s.mu.Unlock()
		if p == "inference/models" {
			all := obj(s.get(overrides, nil))
			global := s.defaultEngine()
			for _, v := range s.inventory() {
				name := filepath.Base(v.path)
				if v.repo != "" && v.format != "gguf" {
					name = v.repo
				}
				if v.label != "" {
					name = v.label
				}
				prefs, _ := resolveOverride(all, v.path, v.q, v.repo)
				if !included[v.path] && !v.partial && (v.format != "gguf" || companion(v.path) == "") {
					row := s.describeEntry(
						v,
						M{
							"id":           v.path,
							"display_name": name,
							"quant":        v.q,
							"loaded":       false,
							"task":         "text-generation",
							"is_gguf":      v.format == "gguf",
						},
						prefs,
						global,
						picker,
					)
					if obj(row["capabilities"])["can_chat"] != false {
						rows = append(rows, row)
					}
				}
			}
		}
		out := M{"object": "list", "data": rows}
		if picker {
			out["capacity"] = s.pickerCapacity()
		}
		return out, nil
	case "inference/status":
		s.mu.Lock()
		defer s.mu.Unlock()
		ids, qs := []string{}, []any{}
		out := M{"loaded": len(s.models) > 0, "is_gguf": len(s.models) > 0, "loading": s.loading != nil}
		for i, srv := range s.models {
			ids = append(ids, srv.id)
			var variant any
			if srv.q != "" {
				variant = srv.q
			}
			qs = append(qs, variant)
			if i == 0 {
				out["is_gguf"] = srv.format == "gguf"
				out["engine"] = srv.engine
				out["active_model"] = srv.id
				out["model_identifier"] = srv.id
				out["gguf_variant"] = variant
				out["context_length"] = srv.ctx
				out["pid"] = srv.pid
			}
		}
		out["serving"] = ids
		out["serving_checkpoints"] = ids
		out["serving_quants"] = qs
		return out, nil
	case "inference/load-progress":
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.loading != nil {
			return s.loading.progress, nil
		}
		return M{"phase": "idle", "fraction": 0}, nil
	case "inference/unload":
		if r.Method != "POST" || id == "" {
			return nil, errors.New("缺少要卸载的模型")
		}
		s.mu.Lock()
		if req := str(m, "cancel_load_request_id"); req != "" {
			if s.loading != nil && s.loading.id == id && s.loading.request == req {
				s.loading.cancel()
				s.mu.Unlock()
				return M{"status": "cancelled"}, nil
			}
			s.mu.Unlock()
			return nil, errors.New("没有匹配的加载任务")
		}
		srv, err := s.unloadCandidate(id, m)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		if srv != nil {
			if s.inUse(srv) > 0 {
				s.mu.Unlock()
				return nil, errors.New("模型正在处理对话或任务，请先停止")
			}
			srv.stop()
		}
		s.mu.Unlock()
		if srv != nil {
			<-srv.done
		}
		return M{"status": "unloaded"}, nil
	case "picker/validate-chat-template":
		t := str(m, "template")
		valid := len(t) < 1<<20 && strings.Count(t, "{{") == strings.Count(t, "}}") &&
			strings.Count(t, "{%") == strings.Count(t, "%}") &&
			strings.Contains(t, "messages")
		return M{"valid": valid, "error": "请检查模板分隔符和 messages 输入"}, nil
	case "inference/engine-route",
		"inference/splash-preview",
		"inference/load",
		"inference/validate",
		"inference/estimate-memory",
		"picker/chat-template":
		if id == "" || r.Method != "POST" && p != "picker/chat-template" {
			return nil, errors.New("未指定模型")
		}
		if !s.owner() || p == "inference/splash-preview" && m["engine"] != "splash" {
			return nil, noAccess
		}
		if p == "inference/load" && str(m, "expected_gguf_stamp") != "" {
			v, stamp, e := droppedGGUF([]string{id})
			if e != nil || stamp != str(m, "expected_gguf_stamp") || v.path != id || q != "" && q != v.q {
				return nil, errors.New("拖入的模型已变化，请重新选择")
			}
			delete(m, "expected_gguf_stamp")
		}
		if m["use_saved_settings"] == true || str(m, "engine") == "" {
			v, _ := s.override(id, q)
			if m["use_saved_settings"] != true {
				v = M{"engine": v["engine"]}
			}
			if v["kv_cache_dtype"] != nil {
				v["cache_type_kv"] = v["kv_cache_dtype"]
			}
			delete(v, "splash_download")
			delete(v, "engine_download")
			delete(v, "load_request_id")
			if str(m, "engine") == "" {
				delete(m, "engine")
			}
			maps.Copy(v, m)
			m = v
		}
		if err := validateNumbers(m); err != nil {
			return nil, err
		}
		plan := s.modelChoice(id, q, m)
		if p == "inference/engine-route" {
			return plan, nil
		}
		choice := plan.Engine
		if expected := str(m, "expected_engine"); expected != "" && expected != choice {
			return nil, errors.New("引擎偏好或模型已变化，请重新检查后加载")
		}
		m["engine"] = choice
		if engines.Server(choice) {
			return s.managedInference(r, p, id, q, m)
		}
		if choice == "splash" {
			if p == "inference/load" {
				return s.loadNative(r, id, q, m, nil)
			}
			v, info, err := s.splashTarget(id, q)
			if err != nil {
				return nil, err
			}
			if p == "picker/chat-template" {
				return nil, errors.New("Splash 自动使用模型模板，不支持自定义模板")
			}
			family, err := checkSplash(v, info, m)
			if err != nil {
				return nil, err
			}
			draft, err := s.localDraft(family, str(m, "splash_draft"))
			if err != nil {
				return nil, err
			}
			if p == "inference/estimate-memory" {
				return splashEstimate(v, draft, m), nil
			}
			env, err := s.splashEnvironment(r.Context(), true)
			if p == "inference/splash-preview" {
				if !s.owner() {
					return nil, noAccess
				}
				if err != nil {
					env["splash_reason"] = err.Error()
				}
				maps.Copy(env, s.previewDraft(id, family, draft))
				return env, nil
			}
			if err != nil {
				return nil, err
			}
			return M{
				"valid":             true,
				"engine":            "splash",
				"context_length":    window(info),
				"context_estimated": true,
				"is_gguf":           v.format == "gguf",
				"is_vision":         false,
				"warning":           "预检通过。Splash 加载时校验张量和模板，并根据 Metal 预算确定可用上下文。",
			}, nil
		}
		checkpoint, known := s.checkpoint(id, q)
		if pythonEngine(choice) && known && checkpoint.supportsTextEngine(choice) &&
			(m["is_lora"] != true || checkpoint.format == "adapter") {
			if m["use_saved_settings"] == true {
				m["n_parallel"] = 1
			}
			if p == "inference/load" {
				return s.loadNative(r, id, q, m, &checkpoint)
			}
			info, _ := checkpoint.metadata()
			opts, draft, optionErr := s.textOptions(choice, checkpoint, info, m)
			if optionErr != nil {
				return nil, optionErr
			}
			if draft != nil {
				checkpoint.size += draft.size
			}
			if p == "picker/chat-template" {
				return M{"chat_template": info["tokenizer.chat_template"]}, nil
			}
			if p == "inference/estimate-memory" {
				quote := estimate(checkpoint, info, m)
				applyMLXEstimate(quote, opts)
				return quote, nil
			}
			if err := checkMLX(checkpoint, info, m); err != nil {
				return nil, err
			}
			out := M{
				"valid":             true,
				"engine":            choice,
				"context_length":    window(info),
				"context_estimated": num(info, "context_length") == 0,
				"is_vision":         info["vision_config"] == true && m["disable_vision"] != true,
			}
			if choice == "transformers" {
				if s.TrainingPython() == "" {
					out["warning"] = "请在运行环境中配置训练 Python"
				}
			} else if err := checkANE(r.Context(), s.mlxPython(), opts); err != nil {
				return nil, err
			} else if _, err := probeApple(r.Context(), s.mlxPython(), choice); err != nil {
				out["warning"] = err.Error()
			}
			return out, nil
		}
		if choice == "transformers" {
			return nil, errors.New("Transformers 需要本地 Safetensors 模型")
		}
		if choice == "mlx-vlm" {
			return nil, errors.New("MLX-VLM 需要本地视觉模型目录")
		}
		if choice == "mlx-lm" {
			return nil, errors.New("独立 mlx-lm 需要本地 MLX 文本模型或兼容的 Safetensors 目录")
		}
		isRepo := validRepo(id)
		_, localGGUF := s.find(id, q)
		if !localGGUF && choice == "llama.cpp" && !gguf(id) &&
			(known || !isRepo || q == "" && !strings.Contains(strings.ToLower(id), "gguf")) {
			return nil, errors.New("llama.cpp 需要 GGUF 权重")
		}
		if !localGGUF && !gguf(id) && choice != "llama.cpp" {
			return nil, errors.New("请选择已下载的文本模型目录或 GGUF 文件，并配置对应引擎")
		}
		if choice != "llama.cpp" {
			return nil, errors.New("GGUF 需要 llama.cpp 引擎")
		}
		if p == "inference/load" {
			return s.load(r, id, q, m)
		}
		v, found := s.find(id, q)
		if !found || v.partial {
			if p == "inference/estimate-memory" {
				return M{"available": false, "reason": "not_downloaded"}, nil
			}
			if isRepo {
				data, e := s.variantsForRepo(r, id, q)
				return M{"valid": e == nil, "is_gguf": true, "message": "加载前需要下载", "size_bytes": data}, e
			}
			return nil, errors.New("未找到完整的 GGUF 文件")
		}
		info, e := readBaseGGUF(v.path)
		if e != nil {
			return nil, e
		}
		if p == "picker/chat-template" {
			return M{"chat_template": info["tokenizer.chat_template"]}, nil
		}
		if p == "inference/estimate-memory" {
			return estimate(v, info, m), nil
		}
		return M{
			"valid":             true,
			"engine":            "llama.cpp",
			"is_gguf":           true,
			"context_length":    window(info),
			"context_estimated": num(info, "context_length") == 0,
			"is_vision":         m["disable_vision"] != true && visionProjector(sidecar(v.path, "mmproj")),
		}, nil
	}
	return nil, pass
}

func (s *Service) variantsForRepo(r *http.Request, id, q string) (int64, error) {
	o, e := s.modelOrigin(r, id, "")
	if e != nil {
		return 0, e
	}
	x, e := o.manifest(r.Context())
	if e != nil {
		return 0, e
	}
	files := x.plans()[q]
	var n int64
	for _, f := range files {
		n += f.Size
	}
	return n, validatePlan(files)
}

func (s *Service) load(r *http.Request, id, q string, m M) (any, error) {
	return s.loadNative(r, id, q, m, nil)
}
func (s *Service) loadNative(r *http.Request, id, q string, m M, checkpoint *weight) (any, error) {
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	release, err := s.compute.reserve(ctx, "load", false, false, cancel)
	if err != nil {
		return nil, err
	}
	defer release()
	stop := context.AfterFunc(r.Context(), cancel)
	defer stop()
	s.mu.Lock()
	if s.loading != nil {
		s.mu.Unlock()
		return nil, errors.New("另一模型正在加载")
	}
	if expected := list(m["expected_resident"]); len(expected) == 2 &&
		(len(s.models) != 1 || expected[0] != s.models[0].id || (expected[1] != s.models[0].q && !(expected[1] == nil && s.models[0].q == ""))) {
		s.mu.Unlock()
		return nil, errors.New("当前模型已变更，请刷新后重试")
	}
	engine := "llama.cpp"
	if engines.Server(str(m, "engine")) {
		engine = str(m, "engine")
	} else if m["engine"] == "splash" {
		engine = "splash"
	} else if checkpoint != nil {
		engine = "mlx-lm"
		if m["engine"] == "mlx-vlm" || m["engine"] == "transformers" {
			engine = str(m, "engine")
		}
	}
	if current := s.resident(id); current != nil && engine == current.engine && (q == "" || current.q == q) &&
		m["force_reload"] != true {
		out := current.row()
		out["status"] = "already_loaded"
		s.mu.Unlock()
		return out, nil
	}
	job := &loading{
		id:       id,
		request:  str(m, "load_request_id"),
		cancel:   cancel,
		progress: M{"phase": "fit", "fraction": 0.02},
	}
	s.loading = job
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.loading = nil; s.mu.Unlock() }()
	if engines.Server(engine) {
		if checkpoint == nil {
			return nil, noAccess
		}
		return s.loadManaged(ctx, job, id, q, m, *checkpoint)
	}
	if engine == "splash" {
		return s.loadSplash(ctx, job, id, q, m)
	}
	if checkpoint != nil {
		v := *checkpoint
		info, _ := v.metadata()
		if base, _ := v.adapterBase(); base != "" {
			original, ok := checkpointWeight(base, "custom", "", "")
			if !ok || !original.supportsTextEngine(engine) || original.format == "adapter" || original.partial {
				return nil, errors.New("请先下载适配器对应的完整本地基座")
			}
			v.parts = append(v.parts, original.parts...)
			v.size += original.size
		}
		if err := checkMLX(v, info, m); err != nil {
			return nil, err
		}
		opts, draft, err := s.textOptions(engine, v, info, m)
		if err != nil {
			return nil, err
		}
		if draft != nil {
			v.size += draft.size
			v.parts = append(v.parts, draft.parts...)
		}
		py := s.mlxPython()
		if engine == "transformers" {
			py = s.TrainingPython()
			if py == "" {
				return nil, errors.New("请在运行环境中配置训练 Python")
			}
		} else if err := checkANE(ctx, py, opts); err != nil {
			return nil, err
		} else if _, err := probeApple(ctx, py, engine); err != nil {
			return nil, err
		}
		srv := newResident(id, q, v, info, m)
		srv.engine = engine
		srv.vision = opts["images"] == true
		template := str(opts, "template")
		if template == "" {
			template = str(info, "tokenizer.chat_template")
		}
		srv.tools = s.cfg.Tools && templateTools(template)
		srv.textOptions = opts
		applyMLXEstimate(srv.memoryEstimate, opts)
		srv.estimated = int64(num(srv.memoryEstimate, "total_bytes"))
		if draft != nil {
			srv.memoryEstimate["draft_bytes"] = draft.size
		}
		return s.activate(ctx, job, srv, py, []string{encode(opts)}, v, m)
	}
	dir, _ := s.engineDir()
	if dir == "" {
		return nil, errors.New("请先在「推理引擎」中安装 llama.cpp 或指定 llama-server 目录")
	}
	v, found := s.find(id, q)
	if (!found || v.partial || str(m, "engram_precision") != "" && engramPath(v.path, str(m, "engram_precision")) == "") &&
		validRepo(id) {
		if m["task_local_only"] == true {
			return nil, errors.New("定时任务仅允许加载已有权重")
		}
		o, e := s.modelOrigin(r, id, "")
		if e != nil {
			return nil, e
		}
		if q == "" {
			x, e := o.manifest(ctx)
			if e != nil {
				return nil, e
			}
			plans := x.plans()
			if _, ok := plans["Q4_K_M"]; ok {
				q = "Q4_K_M"
			} else if len(plans) == 1 {
				for k := range plans {
					q = k
				}
			} else {
				return nil, errors.New("请在模型库选择量化版本")
			}
		}
		d, attached, e := s.startDownload(o, id, q, "", "", "load", str(m, "engram_precision"), "", nil)
		if e != nil {
			return nil, e
		}
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
	wait:
		for {
			select {
			case <-ctx.Done():
				if !attached {
					d.cancel()
				}
				return nil, ctx.Err()
			case <-ticker.C:
				s.mu.Lock()
				job.progress = M{"phase": "downloading", "fraction": float64(d.bytes) / float64(max(1, d.total)), "bytes_total": d.total, "bytes_loaded": d.bytes}
				s.mu.Unlock()
			case <-d.done:
				if d.state != "complete" {
					return nil, fmt.Errorf("下载未完成 %s", d.problem)
				}
				v = diskWeight(d.path, "hf_cache", id, "")
				found = true
				break wait
			}
		}
	}
	if !found || v.partial {
		return nil, errors.New("模型不存在或分片不完整")
	}
	info, e := readBaseGGUF(v.path)
	if e != nil {
		return nil, e
	}
	srv := newResident(id, q, v, info, m)
	srv.engine = "llama.cpp"
	template := str(m, "chat_template_override")
	if template == "" {
		template = str(info, "tokenizer.chat_template")
	}
	srv.tools = s.cfg.Tools && templateTools(template) && !slices.Contains(list(m["llama_extra_args"]), any("--no-jinja"))
	srv.vision = visionProjector(srv.proj)
	if precision := str(m, "engram_precision"); precision != "" {
		srv.ple = engramPath(v.path, precision)
		if srv.ple == "" {
			return nil, errors.New("请先下载指定的 Engram 表")
		}
	}
	options, lora, e := collectAdapters(srv, info, m)
	if e != nil {
		return nil, e
	}
	args, e := s.llamaArguments(srv, options, hostenv.LlamaBackend(dir))
	if e != nil {
		return nil, e
	}
	return s.activate(ctx, job, srv, dir, append(args, lora...), v, m)
}
func newResident(id, q string, v weight, info, m M) *server {
	srv := &server{
		instance:     randomID(),
		id:           id,
		repo:         v.repo,
		q:            q,
		file:         v.path,
		format:       v.format,
		dependencies: v.parts,
		ctx:          num(m, "max_seq_length"),
		done:         make(chan struct{}),
		key:          randomID(),
		alias:        "bq-" + randomID(),
	}
	if srv.ctx == 0 {
		srv.ctx = window(info)
		srv.contextEstimated = num(info, "context_length") != srv.ctx
	}
	if v.repo != "" && v.format != "gguf" {
		srv.name = v.repo
	}
	if approved, ok := m["_registered"].(registeredName); ok {
		srv.apiLoaded = true
		if repo, ok := m["_registered_repo"].(registeredName); ok && validRepo(string(repo)) {
			srv.repo = string(repo)
		}
		srv.name = string(approved)
	}
	if v.format == "gguf" {
		if m["disable_vision"] != true {
			srv.proj = sidecar(v.path, "mmproj")
		}
	}
	srv.memoryEstimate = estimate(v, info, m)
	srv.estimated = int64(num(srv.memoryEstimate, "total_bytes"))
	return srv
}

func (s *Service) activate(
	ctx context.Context,
	job *loading,
	srv *server,
	dir string,
	args []string,
	v weight,
	m M,
) (any, error) {
	if m["idle_seconds"] != nil {
		if e := validateRange(m, "idle_seconds", 0, 604800, true); e != nil {
			return nil, e
		}
		d := time.Duration(num(m, "idle_seconds")) * time.Second
		srv.idleAfter = &d
	}
	mode := s.get("multi_model_mode", "off")
	keep := m["alongside"] == true || mode == "always"
	vm, vmErr := mem.VirtualMemory()
	discrete := srv.managed != nil && (srv.managed.device == "cuda" || srv.managed.device == "rocm") &&
		!engines.NPU(srv.engine)
	if srv.estimated <= 0 || !discrete && vmErr == nil && uint64(srv.estimated) > vm.Total {
		return nil, errors.New("模型预计内存超过物理内存，请缩短上下文或选择更小模型")
	}
	if mode == "fit" && !keep && vmErr == nil {
		keep = vm.Available > uint64(srv.estimated)+(2<<30)
	}
	s.mu.Lock()
	var evict []*server
	total := srv.estimated
	for _, old := range s.models {
		if !keep || old.matches(srv.id) || old.file == srv.file {
			evict = append(evict, old)
		} else {
			total += old.estimated
		}
	}
	if !discrete && vmErr == nil && total > srv.estimated &&
		(uint64(total) > vm.Total || uint64(srv.estimated) > vm.Available) {
		s.mu.Unlock()
		return nil, errors.New("并存内存不足，请先卸载其他模型或缩短上下文")
	}
	// Each Splash instance otherwise plans against the entire Mac.
	if srv.engine == "splash" && total > srv.estimated && vmErr == nil && num(m, "splash_memory_gib") == 0 {
		remaining := min(vm.Available, vm.Total-uint64(total-srv.estimated))
		args = append(args, "--max-memory", strconv.FormatUint(remaining, 10))
	}
	for _, g := range s.active {
		if slices.Contains(evict, g.srv) || m["require_idle"] == true && !keep {
			s.mu.Unlock()
			return nil, errors.New("有正在生成的对话，请先停止")
		}
	}
	if ctx.Err() != nil {
		s.mu.Unlock()
		return nil, ctx.Err()
	}
	job.progress = M{"phase": "loading_weights", "fraction": 0.2, "file": v.path, "bytes_total": v.size}
	for _, old := range evict {
		s.retireWithSlots(old)
	}
	s.mu.Unlock()
	for _, old := range evict {
		<-old.done
	}
	if e := s.spawn(ctx, dir, srv, args); e != nil {
		return nil, e
	}
	out := srv.row()
	out["status"] = "loaded"
	return out, nil
}

var extras = map[string]int{
	"--lora":             1,
	"--lora-scaled":      2,
	"--top-k":            1,
	"--top-p":            1,
	"--min-p":            1,
	"--temp":             1,
	"--seed":             1,
	"--threads":          1,
	"-t":                 1,
	"--threads-batch":    1,
	"--flash-attn":       1,
	"-fa":                1,
	"--rope-scaling":     1,
	"--rope-freq-base":   1,
	"--rope-freq-scale":  1,
	"--rope-scale":       1,
	"--no-kv-offload":    0,
	"--no-context-shift": 0,
	"--context-shift":    0,
	"--no-warmup":        0,
	"--no-op-offload":    0,
	"--no-host":          0,
	"--cpu-moe":          0,
	"--mlock":            0,
	"--no-mmap":          0,
	"--reasoning-format": 1,
	"--repeat-penalty":   1,
	"--batch-size":       1,
	"--ubatch-size":      1,
	"--cache-reuse":      1,
	"--no-cache-prompt":  0,
	"--split-mode":       1,
	"--main-gpu":         1,
	"--prio":             1,
	"--spec-type":        1,
	"--no-jinja":         0,
}

func (s *Service) arguments(srv *server, m M) ([]string, error) { return s.llamaArguments(srv, m, "") }
func (s *Service) llamaArguments(srv *server, m M, installed string) ([]string, error) {
	if err := validateNumbers(m); err != nil {
		return nil, err
	}
	a := []string{"--model", srv.file, "--alias", srv.alias, "--no-webui", "--jinja"}
	add := func(flag string, v any) { a = append(a, flag, fmt.Sprint(v)) }
	parallel := max(1, num(m, "n_parallel"))
	if parallel > 64 || srv.ctx < 0 || srv.ctx > 1<<24 {
		return nil, errors.New("上下文或并行请求数无效")
	}
	add("--parallel", parallel)
	if n := num(m, "max_seq_length"); n > 0 {
		add("--ctx-size", n*parallel)
	}
	if srv.ple != "" {
		add("--ple", srv.ple)
	}
	if srv.proj != "" {
		add("--mmproj", srv.proj)
	}
	for _, key := range []string{
		"n_batch",
		"n_ubatch",
		"ctx_checkpoints",
		"cache_ram",
		"reasoning_budget",
		"reasoning_budget_message",
		"spec_draft_n_max",
		"load_mode",
		"chat_template_override",
		"engine_seed",
	} {
		flag := map[string]string{"n_batch": "batch-size", "n_ubatch": "ubatch-size", "chat_template_override": "chat-template", "engine_seed": "seed"}[key]
		if flag == "" {
			flag = strings.ReplaceAll(key, "_", "-")
		}
		if val := m[key]; val != nil && val != "" {
			if key == "reasoning_budget" && num(m, key) == -1 {
				continue
			}
			if _, numeric := loadLimits[key]; numeric {
				add("--"+flag, num(m, key))
			} else {
				text, ok := val.(string)
				if !ok || strings.HasPrefix(text, "--") || strings.ContainsRune(text, 0) {
					return nil, fmt.Errorf("%s 参数值无效", key)
				}
				add("--"+flag, text)
			}
		}
	}
	if t := str(m, "cache_type_kv"); t != "" {
		add("--cache-type-k", t)
		add("--cache-type-v", t)
	}
	if str(m, "load_mode") == "" && s.get("model_memory_keep_resident", false) == true &&
		s.get("model_memory_no_ram_reserve", false) != true {
		add("--load-mode", "mmap+mlock")
	}
	requested, _ := s.llamaRequest()
	cpuOnly := requested == "cpu" || installed == "cpu"
	if installed == "" && requested != "auto" {
		installed = requested
	}
	prefix := llamaDevice(installed, s.training.device)
	if cpuOnly {
		add("--device", "none")
		add("--gpu-layers", 0)
	} else if m["gpu_memory_mode"] == "manual" && num(m, "gpu_layers") >= 0 {
		add("--gpu-layers", num(m, "gpu_layers"))
	}
	if num(m, "n_cpu_moe") > 0 {
		add("--n-cpu-moe", num(m, "n_cpu_moe"))
	}
	if !cpuOnly && m["tensor_parallel"] == true {
		add("--split-mode", "tensor")
	}
	for _, k := range []string{"gpu_ids", "tensor_split"} {
		vals := []string{}
		for _, v := range list(m[k]) {
			n := v.(float64) // validated by validateNumbers
			t := strconv.FormatFloat(n, 'f', -1, 64)
			if k == "gpu_ids" {
				t = prefix + t
			}
			vals = append(vals, t)
		}
		if !cpuOnly && len(vals) > 0 {
			flag := "--device"
			if k == "tensor_split" {
				flag = "--tensor-split"
			}
			add(flag, strings.Join(vals, ","))
		}
	}
	if fraction, ok := s.get("vram_budget_fraction", nil).(float64); ok && fraction > 0 && fraction <= 1 &&
		runtime.GOOS == "darwin" {
		if vm, e := mem.VirtualMemory(); e == nil {
			add("--fit-target", int(float64(vm.Total>>20)*(1-fraction)))
		}
	}
	spec := str(m, "speculative_type")
	draft := str(m, "spec_draft_model")
	if spec != "" && spec != "auto" {
		t := map[string]string{
			"off":       "none",
			"mtp":       "draft-mtp",
			"ngram":     "ngram-mod",
			"mtp+ngram": "draft-mtp,ngram-mod",
			"dflash":    "draft-dflash",
			"dspark":    "draft-dspark",
			"eagle3":    "draft-eagle3",
		}[spec]
		if t == "" {
			return nil, errors.New("不支持该推测解码模式")
		}
		add("--spec-type", t)
		if draft == "" {
			draft = sidecar(srv.file, spec)
		}
	}
	if draft != "" {
		if !filepath.IsAbs(draft) || !gguf(draft) {
			return nil, errors.New("草稿模型需为本地 GGUF")
		}
		add("--spec-draft-model", draft)
		srv.dependencies = append(srv.dependencies, draft)
	}
	if v := str(m, "spec_draft_cache_type"); v != "" {
		add("--spec-draft-type-k", v)
		add("--spec-draft-type-v", v)
	}
	for args := list(m["llama_extra_args"]); len(args) > 0; {
		flag, _ := args[0].(string)
		n, ok := extras[flag]
		if !ok || len(args) <= n {
			return nil, fmt.Errorf("不允许或不完整的 llama-server 参数 %q", flag)
		}
		if flag == "--lora" || flag == "--lora-scaled" {
			path, _ := args[1].(string)
			if !filepath.IsAbs(path) || !gguf(path) {
				return nil, errors.New("适配器需要本地 GGUF 的绝对路径")
			}
			srv.dependencies = append(srv.dependencies, path)
		}
		a = append(a, flag)
		for index, v := range args[1 : n+1] {
			value, ok := v.(string)
			if !ok {
				return nil, errors.New("附加参数值无效")
			}
			parsed, err := extraValue(flag, index, value)
			if err != nil {
				return nil, err
			}
			a = append(a, parsed)
		}
		args = args[n+1:]
	}
	return a, nil
}

var loopback = &http.Client{
	Transport:     &http.Transport{MaxIdleConnsPerHost: 8, IdleConnTimeout: 30 * time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (srv *server) do(ctx context.Context, path string, body M) (*http.Response, error) {
	if path == "/v1/chat/completions" && body != nil {
		srv.slots.observe(ctx)
	}
	if pythonEngine(srv.engine) && path == "/v1/chat/completions" && body != nil {
		format := str(obj(body["response_format"]), "type")
		if body["tools"] != nil || format == "json_object" || format == "json_schema" {
			return srv.workerCompletion(ctx, body)
		}
	}
	return srv.doRaw(ctx, path, body)
}

func (srv *server) doRaw(ctx context.Context, path string, body M) (*http.Response, error) {
	method := "GET"
	var data io.Reader
	if body != nil {
		method = "POST"
		if srv.engine == "splash" {
			var err error
			body, err = srv.splashPayload(body)
			if err != nil {
				return nil, err
			}
		}
		if srv.managed != nil && path == "/v1/chat/completions" {
			var err error
			body, err = srv.managedPayload(body)
			if err != nil {
				return nil, err
			}
		}
		b, e := json.Marshal(body)
		if e != nil {
			return nil, e
		}
		data = bytes.NewReader(b)
	}
	req, e := http.NewRequestWithContext(ctx, method, srv.base+path, data)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Authorization", "Bearer "+srv.key)
	req.Header.Set("Content-Type", "application/json")
	client := srv.client
	if client == nil {
		client = loopback
	}
	if srv.compute == nil {
		return client.Do(req)
	}
	reqCtx, cancel := context.WithCancel(ctx)
	release, err := srv.compute.reserve(reqCtx, "inference", false, false, cancel)
	if err != nil {
		cancel()
		return nil, err
	}
	res, err := client.Do(req.WithContext(reqCtx))
	if err != nil {
		release()
		cancel()
		return nil, err
	}
	res.Body = &reservedBody{ReadCloser: res.Body, release: func() { cancel(); release() }}
	return res, nil
}

func (s *Service) spawn(ctx context.Context, dir string, srv *server, args []string) error {
	if srv.managed != nil {
		return s.spawnManaged(ctx, srv)
	}
	lifetime, cancel := context.WithCancel(s.ctx)
	srv.cancel = cancel
	var cmd *exec.Cmd
	cleanup := func() {}
	if srv.engine == "splash" {
		var err error
		cmd, cleanup, err = srv.splashProcess(lifetime, dir, args)
		if err != nil {
			cancel()
			return err
		}
	} else {
		listener, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			cancel()
			return e
		}
		srv.base = "http://" + listener.Addr().String()
		port := listener.Addr().(*net.TCPAddr).Port

		bin := "llama-server"
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		args = s.slotArgs(srv, join(dir, bin), args)
		cmd = exec.CommandContext(lifetime, join(dir, bin), append(args, "--host", "127.0.0.1", "--port", strconv.Itoa(port))...)
		if pythonEngine(srv.engine) {
			worker := inferenceWorker
			if plan, ok := srv.textOptions["acceleration"].(*mlxPlan); ok && plan != nil {
				worker = mlxAcceleration + "\n" + worker
			}
			cmd = exec.CommandContext(lifetime, dir, "-IB", "-c", worker, srv.file, srv.alias, strconv.Itoa(srv.ctx), strconv.Itoa(port), srv.engine)
			cmd.Stdin = strings.NewReader(args[0])
			cmd.Env = append(mlxEnv(), "BQ_MODEL_KEY="+srv.key)
			if mask := str(srv.textOptions, "devices"); mask != "" {
				cmd.Env = append(cmd.Env, acceleratorMask(str(srv.textOptions, "device_type"), mask)...)
			}
		} else {
			cmd.Dir = dir
			for _, v := range os.Environ() {
				key, _, _ := strings.Cut(v, "=")
				if !strings.HasPrefix(key, "LLAMA_") && !strings.HasPrefix(key, "HF_") && !strings.HasPrefix(key, "HUGGINGFACE_") &&
					!strings.HasSuffix(key, "_API_KEY") && !strings.HasSuffix(key, "_TOKEN") && !strings.HasSuffix(key, "_SECRET") {
					cmd.Env = append(cmd.Env, v)
				}
			}
			cmd.Env = append(cmd.Env, "LLAMA_API_KEY="+srv.key)
		}
		listener.Close()
	}
	output := s.engineLog(srv)
	if srv.privateHelper {
		output.sink = nil
	}
	cmd.Stdout = output
	cmd.Stderr = cmd.Stdout
	cmd.WaitDelay = time.Second
	if srv.splashAuto {
		if err := s.trustedSplash(dir, true); err != nil {
			cleanup()
			cancel()
			return err
		}
	}
	var closeChild func()
	if plan, ok := srv.textOptions["acceleration"].(*mlxPlan); ok && plan.Verify {
		var e error
		closeChild, e = attachMLXVerification(cmd, num(srv.textOptions, "depth"))
		if e != nil {
			cleanup()
			cancel()
			return e
		}
	}
	startErr := cmd.Start()
	if closeChild != nil {
		closeChild()
	}
	if startErr != nil {
		cleanup()
		cancel()
		return startErr
	}
	srv.pid = cmd.Process.Pid
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		err := cmd.Wait()
		output.flush()
		unexpected := lifetime.Err() == nil
		if srv.engine == "splash" {
			if unexpected {
				_ = cmd.Cancel()
			}
		}
		cancel()
		cleanup()
		s.mu.Lock()
		s.models = slices.DeleteFunc(s.models, func(x *server) bool { return x == srv })
		close(srv.done)
		s.mu.Unlock()
		if unexpected {
			s.log(fmt.Sprintf("%s 异常退出 %v %s", srv.engine, err, output.message()))
		}
	}()
	ready, stop := context.WithTimeout(ctx, 8*time.Minute)
	defer stop()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ready.Done():
			cancel()
			<-srv.done
			return ready.Err()
		case <-srv.done:
			return fmt.Errorf("%s 启动失败 %s", srv.engine, output.message())
		case <-ticker.C:
			probe, done := context.WithTimeout(ready, time.Second)
			healthy := false
			if srv.engine == "splash" {
				healthy = srv.splashReady(probe)
			} else if res, e := srv.do(probe, "/health", nil); e == nil {
				healthy = res.StatusCode == 200
				res.Body.Close()
			}
			if healthy && srv.engine != "splash" {
				healthy = false
				if res, e := srv.do(probe, "/v1/models", nil); e == nil {
					b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
					res.Body.Close()
					healthy = res.StatusCode == 200 && bytes.Contains(b, []byte(srv.alias))
				}
			}
			if healthy && srv.engine == "llama.cpp" {
				if res, e := srv.do(probe, "/props", nil); e == nil {
					var props M
					if json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&props) == nil {
						if n := num(obj(props["default_generation_settings"]), "n_ctx"); n > 0 {
							srv.ctx = n
							srv.contextEstimated = false
						}
						if vis, ok := obj(props["modalities"])["vision"].(bool); ok {
							srv.vision = vis
						}
					}
					res.Body.Close()
				}
			}
			done()
			if healthy {
				if len(srv.adapters) > 0 {
					if e := srv.applyAdapters(ready, srv.adapters); e != nil {
						cancel()
						<-srv.done
						return e
					}
				}
				s.transferSlots(ready, srv, false)
				s.mu.Lock()
				if lifetime.Err() == nil && ready.Err() == nil {
					srv.lastUsed = time.Now()
					if srv.engine == "splash" {
						s.wg.Go(func() { s.monitorSplash(lifetime, srv) })
					}
					if !srv.privateHelper {
						srv.compute = s.compute
						s.models = append([]*server{srv}, s.models...)
					}
					s.mu.Unlock()
					return nil
				}
				s.mu.Unlock()
			}
		}
	}
}

// Caller holds s.mu. Multiple variants of one repository can be resident.
// Match the requested instance before stopping anything, including a reload
// which happens to reuse the same pid.
func (s *Service) unloadCandidate(id string, m M) (*server, error) {
	if m["expected_pid"] == nil && m["expected_instance"] == nil {
		return s.resident(id), nil
	}
	pid, instance := num(m, "expected_pid"), str(m, "expected_instance")
	for _, srv := range s.models {
		if srv.stopping || !srv.matches(id) || pid <= 0 || srv.pid != pid {
			continue
		}
		if m["expected_instance"] != nil && (instance == "" || instance != srv.instance) {
			continue
		}
		return srv, nil
	}
	return nil, errors.New("进程已变化，请刷新后重试")
}
