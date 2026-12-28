package native

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"bqtrain/internal/engines"
)

func (s *Service) managedInference(r *http.Request, path, id, q string, opts M) (any, error) {
	engine := str(opts, "engine")
	if s.member != nil || !s.owner() {
		return nil, noAccess
	}
	if engines.NPU(engine) {
		return s.npuInference(r, path, id, q, opts)
	}
	v, ok := s.checkpoint(id, q)
	if engine == engines.Strata {
		v, ok = s.find(id, q)
	}
	if !ok {
		return nil, errors.New("需要先下载完整的本机模型，再使用此引擎")
	}
	info, e := v.metadata()
	if e != nil {
		return nil, e
	}
	if e = managedFormat(engine, v, info); e != nil {
		return nil, e
	}
	if opts["is_lora"] == true || len(list(opts["llama_extra_args"])) > 0 || str(opts, "chat_template_override") != "" {
		return nil, errors.New("此引擎使用模型原始模板，不接受 llama.cpp 附加参数和适配器")
	}
	store := s.engineStore()
	if path == "picker/chat-template" {
		return M{"chat_template": info["tokenizer.chat_template"]}, nil
	}
	if path == "inference/estimate-memory" {
		return managedEstimate(v, info, opts), nil
	}
	if store.Platform.Release(engine).Reason != "" {
		return nil, errors.New(store.Platform.Release(engine).Reason)
	}
	if path == "inference/load" {
		if engine == engines.Strata &&
			(opts["engine_download"] != true || opts["task_local_only"] == true || location(r.Context()).Remote) {
			return nil, errors.New("Strata 首次启动可能下载计算组件和配套文件，请在本机的模型设置中确认加载")
		}
		if e = s.checkCode(opts, v.path); e != nil {
			return nil, e
		}
		return s.loadNative(r, id, q, opts, &v)
	}
	plan := &managedPlan{runtime: engines.Runtime{ID: engine}, device: store.Platform.Device, info: info}
	if e = plan.prepareGPU(&s.training, s.training.liveCards(r.Context()), opts, positiveMetric(s.get("vram_budget_fraction", .9))); e != nil {
		return nil, e
	}
	if e = plan.options(opts); e != nil {
		return nil, e
	}
	result := M{
		"valid":             true,
		"engine":            engine,
		"is_vision":         plan.vision,
		"is_gguf":           v.format == "gguf",
		"context_length":    window(info),
		"context_estimated": num(info, "context_length") == 0,
		"fraction":          plan.fraction,
		"tool_parser":       plan.toolParser,
	}
	if info["auto_map"] != nil && encode(info["auto_map"]) != "{}" {
		result["requires_trust_remote_code"] = true
		result["local_path"] = v.path
	}
	if _, e = store.Runtime(engine); e != nil {
		result["warning"] = e.Error()
	}
	return result, nil
}

func managedEstimate(v weight, info, m M) M {
	opts := maps.Clone(m)
	opts["n_parallel"] = max(1, num(m, "engine_parallel_requests"))
	if m["engine_kv_cache_dtype"] == "fp8" {
		opts["mlx_kv_quant"] = "8"
	}
	opts["gpu_memory_mode"] = "auto"
	if str(info, "quant_method") == "" {
		switch m["engine_precision"] {
		case "fp8", "int8":
			v.size = v.size/2 + v.size/16
		case "int4":
			v.size = v.size/4 + v.size/16
		}
	}
	return estimate(v, info, opts)
}

func (s *Service) loadManaged(ctx context.Context, j *loading, id, q string, m M, v weight) (any, error) {
	engine := str(m, "engine")
	store := s.engineStore()
	if !s.owner() || s.member != nil {
		return nil, noAccess
	}
	release, e := s.managed.lease(engine)
	if e != nil {
		return nil, e
	}
	keep := false
	defer func() {
		if !keep {
			release()
		}
	}()
	rt, e := store.Runtime(engine)
	if e != nil {
		return nil, e
	}
	p := &managedPlan{runtime: rt, root: s.root, data: store.Data(engine), model: v.path, device: store.Platform.Device}
	if engines.NPU(engine) {
		if e = p.setupNPU(v, m); e != nil {
			return nil, e
		}
	} else {
		p.info, e = v.metadata()
		if e != nil {
			return nil, e
		}
		if e = managedFormat(engine, v, p.info); e != nil {
			return nil, e
		}
		if e = p.prepareGPU(&s.training, s.training.liveCards(ctx), m, positiveMetric(s.get("vram_budget_fraction", .9))); e != nil {
			return nil, e
		}
		if e = p.options(m); e != nil {
			return nil, e
		}
		if m["trust_remote_code"] == true {
			if engine != engines.VLLM && engine != engines.SGLang {
				return nil, errReview
			}
			p.trusted, _ = m["_code_review"].(*codeReview)
			if p.trusted == nil || p.trusted.Source != v.path {
				return nil, errReview
			}
		}
	}
	if e = os.MkdirAll(p.data, 0700); e != nil {
		return nil, e
	}
	cleanup := func() {}
	if p.trusted != nil {
		p.model, cleanup, e = p.pinModel(ctx)
		if e != nil {
			return nil, e
		}
		defer func() {
			if !keep {
				cleanup()
			}
		}()
		p.add("--trust-remote-code")
	}
	if rt.WSL {
		p.model, e = engines.WSLPath(p.model)
		if e != nil {
			return nil, e
		}
	}
	srv := newResident(id, q, v, p.info, m)
	srv.engine = engine
	srv.managed = p
	srv.vision = p.vision
	srv.tools = s.cfg.Tools &&
		(p.toolParser != "" || engine == engines.Strata && templateTools(str(p.info, "tokenizer.chat_template")))
	srv.memoryEstimate = managedEstimate(v, p.info, m)
	srv.estimated = int64(num(srv.memoryEstimate, "total_bytes"))
	if engine == engines.Strata {
		srv.vision = m["disable_vision"] != true && visionProjector(srv.proj)
	}
	p.onExit = func() { cleanup(); release() }
	out, e := s.activate(ctx, j, srv, rt.Directory, nil, v, m)
	if e != nil {
		return nil, e
	}
	keep = true

	return out, nil
}

// A reviewed script must be the exact script imported by the server. Copy
// reviewed source/config bytes into a fresh tree. Only data files can be
// linked; never link an entire repository, Python path or import cache.
func (p *managedPlan) pinModel(ctx context.Context) (string, func(), error) {
	grant := p.trusted
	dst, e := os.MkdirTemp(p.data, "model-")
	if e != nil {
		return "", nil, e
	}
	cleanup := func() { _ = os.RemoveAll(dst) }
	seen := map[string]bool{}
	visits := 0
	e = filepath.WalkDir(p.model, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		visits++
		if visits > 8192 {
			return errMissingReview
		}
		if file == p.model {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") || d.Name() == "__pycache__" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		name, e := filepath.Rel(p.model, file)
		if e != nil || !filepath.IsLocal(name) || reviewUnsafe(name) {
			return errReview
		}
		target := filepath.Join(dst, name)
		if e = os.MkdirAll(filepath.Dir(target), 0700); e != nil {
			return e
		}
		if reviewFile(name) {
			rel := filepath.ToSlash(name)
			raw := smallFile(file)
			if raw == nil || grant.Files[rel] != fmt.Sprintf("%x", sha256.Sum256(raw)) {
				return errReview
			}
			seen[rel] = true
			return os.WriteFile(target, raw, 0600)
		}
		ext := strings.ToLower(filepath.Ext(name))
		if !slices.Contains(
			[]string{".safetensors", ".json", ".jinja", ".tiktoken", ".txt", ".model", ".vocab", ".bpe"},
			ext,
		) {
			return nil
		}
		origin, e := filepath.EvalSymlinks(file)
		if e != nil {
			return e
		}
		st, e := os.Stat(origin)
		if e != nil || !st.Mode().IsRegular() {
			return errReview
		}
		if ext == ".safetensors" {
			if e = os.Link(origin, target); e == nil {
				return nil
			}
			if e = os.Symlink(origin, target); e != nil {
				return errors.New("无法在临时模型目录链接权重，请将工作区与模型放在同一磁盘")
			}
			return nil
		}
		if st.Size() > 256<<20 {
			return errReview
		}
		in, e := os.Open(origin)
		if e != nil {
			return e
		}
		defer in.Close()
		out, e := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		n, e := io.Copy(out, io.LimitReader(in, st.Size()+1))
		closeErr := out.Close()
		if e != nil || n != st.Size() {
			return errReview
		}
		return closeErr
	})
	if e == nil && len(seen) != len(grant.Files) {
		e = errReview
	}
	if e != nil {
		cleanup()
		return "", nil, e
	}
	return dst, cleanup, nil
}
