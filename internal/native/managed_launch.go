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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"bqtrain/internal/engines"
	"bqtrain/internal/hostenv"
)

func (p *managedPlan) command(ctx context.Context, srv *server, port int) (*exec.Cmd, func(), error) {
	rt := p.runtime
	base := p.data
	tmp, e := os.MkdirTemp(base, "session-")
	if e != nil {
		return nil, nil, e
	}
	ready := false
	defer func() {
		if !ready {
			_ = os.RemoveAll(tmp)
		}
	}()
	host := "127.0.0.1"
	bind := []string{"--host", host, "--port", strconv.Itoa(port)}
	length := strconv.Itoa(srv.ctx)
	mask := strings.Join(p.ids, ",")
	env := []string{
		"HF_HUB_OFFLINE=1",
		"TRANSFORMERS_OFFLINE=1",
		"HF_DATASETS_OFFLINE=1",
		"HF_HUB_DISABLE_TELEMETRY=1",
		"DO_NOT_TRACK=1",
		"VLLM_NO_USAGE_STATS=1",
		"PYTHONNOUSERSITE=1",
		"PYTHONDONTWRITEBYTECODE=1",
	}
	if mask != "" {
		env = append(env, acceleratorMask(p.device, mask)...)
	}
	dir := tmp
	args := []string{}
	cleanup := func() {}
	switch rt.ID {
	case engines.VLLM, engines.SGLang:
		if rt.ID == engines.VLLM {
			args = []string{
				"-IB",
				"-m",
				"vllm.entrypoints.cli.main",
				"serve",
				p.model,
				"--max-model-len",
				length,
				"--generation-config",
				"vllm",
			}
			env = append(env, "VLLM_API_KEY="+srv.key, "VLLM_HOST_IP="+host, "VLLM_WORKER_MULTIPROC_METHOD=spawn")
		} else {
			args = []string{"-IB", "-m", "sglang.launch_server", "--model-path", p.model, "--context-length", length, "--api-key", srv.key}
		}
		args = append(args, bind...)
		args = append(args, "--served-model-name", srv.alias)
		args = append(args, p.args...)
		if rt.WSL {
			cmd, stop, e := engines.WSLServer(ctx, p.root, rt, randomID(), env, args)
			if e != nil {
				return nil, nil, e
			}
			ready = true
			return cmd, func() { stop(); _ = os.RemoveAll(tmp) }, nil
		}
		env = append(env, "HF_HOME="+join(tmp, "hf"))
	case engines.ExLlama:
		settings := M{"network": M{"host": host, "port": port, "api_servers": []string{"OAI"}, "disable_auth": false},
			"logging": M{
				"log_auth_keys": false,
			}, "model": M{"model_dir": filepath.Dir(p.model), "model_name": filepath.Base(p.model),
				"max_seq_len": srv.ctx, "cache_size": srv.ctx, "chunk_size": min(2048, srv.ctx), "vision": p.vision}}
		for name, v := range map[string]M{"config.yml": settings, "api_tokens.yml": {"api_key": srv.key, "admin_key": randomID()}} {
			if e = hostenv.WritePrivate(join(tmp, name), []byte(encode(v))); e != nil {
				return nil, nil, e
			}
		}
		args = []string{"-EBs", rt.Script}
	case engines.Strata:
		// launch returns after starting a detached engine. Give it its own
		// home and preset, so --stop can never target the user's own Strata.
		env = append(
			env,
			"HOME="+tmp,
			"USERPROFILE="+tmp,
			"APPDATA="+tmp,
			"LOCALAPPDATA="+tmp,
			"XDG_CONFIG_HOME="+tmp,
			"XDG_DATA_HOME="+tmp,
			"STRATA_HOME="+join(tmp, ".strata"),
			"BQ_STRATA_KEY="+srv.key,
		)
		env = append(env, "XDG_CACHE_HOME="+join(base, "cache"))
		prefix := []string{"-EBs", rt.Script, "launch"}
		args = append(
			slices.Clone(prefix),
			"--access",
			"local",
			"--api-key-env",
			"BQ_STRATA_KEY",
			"--port",
			strconv.Itoa(port),
			"--context",
			length,
			"--model-path",
			p.model,
			"--data-dir",
			join(base, "models"),
			"--no-tui",
			"--tune",
			"skip",
			"--yes",
		)
		if !srv.vision {
			args = append(args, "--vision", "off")
		}
		args = append(args, p.args...)
		cleanup = func() {
			stop, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			c := exec.CommandContext(stop, rt.Executable, append(prefix, "--stop")...)
			c.Dir = dir
			c.Env = append(engines.Environment(), env...)
			hostenv.IsolateProcess(c)
			_ = c.Run()
		}
	case engines.FastFlow:
		args = []string{"serve"}
		if p.tag != "" {
			args = append(args, p.tag)
		} else {
			args = append(args, "--model-dir", p.model, "--family", p.family)
		}
		args = append(args, bind...)
		args = append(args, "--ctx-len", length, "--quiet")
		args = append(args, p.args...)
		env = append(env, "FLM_MODEL_PATH="+join(base, "models"), "FLM_LOG_CONTENT=0", "FLM_LOG_RAW_OUTPUT=0")
		dir = rt.Directory
	case engines.Lemonade:
		args = append([]string{base}, bind...)
		args = append(args, "--no-discovery")
		env = append(env, "LEMONADE_API_KEY="+srv.key, "LEMONADE_CACHE_DIR="+join(base, "cache"))
		dir = rt.Directory
	default:
		return nil, nil, noAccess
	}
	cmd := exec.CommandContext(ctx, rt.Executable, args...)
	cmd.Env = append(engines.Environment(), env...)
	cmd.Dir = dir
	hostenv.IsolateProcess(cmd)
	ready = true
	return cmd, func() { cleanup(); _ = os.RemoveAll(tmp) }, nil
}

type managedTail struct {
	sync.Mutex
	last string
	key  string
}

func (t *managedTail) Write(b []byte) (int, error) {
	t.Lock()
	defer t.Unlock()
	t.last += string(b)
	if len(t.last) > 16384 {
		t.last = t.last[len(t.last)-16384:]
	}
	return len(b), nil
}
func (t *managedTail) message() string {
	t.Lock()
	defer t.Unlock()
	line := strings.ReplaceAll(t.last, t.key, "[hidden]")
	rows := strings.Split(strings.TrimSpace(line), "\n")
	for i := range rows {
		rows[i] = hostenv.SafeLine(rows[i])
	}
	return strings.Join(rows[max(0, len(rows)-4):], "\n")
}

func (srv *server) managedReady(ctx context.Context) (bool, error) {
	res, e := srv.do(ctx, "/v1/models", nil)
	if e != nil {
		return false, nil
	}
	defer res.Body.Close()
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return false, errors.New("推理引擎拒绝本轮启动凭据")
	}
	if res.StatusCode != 200 {
		return false, nil
	}
	var response struct {
		Data []struct {
			ID           string `json:"id"`
			Context      int    `json:"max_model_len"`
			Capabilities M      `json:"capabilities"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&response) != nil {
		return false, nil
	}
	for _, item := range response.Data {
		if item.ID == "" {
			continue
		}
		switch srv.engine {
		case engines.VLLM, engines.SGLang:
			if item.ID != srv.alias {
				continue
			}
		case engines.Lemonade:
			if item.ID != srv.managed.tag {
				continue
			}
		case engines.FastFlow:
			if srv.managed.tag != "" && item.ID != srv.managed.tag && len(response.Data) > 1 {
				continue
			}
			if supported, ok := item.Capabilities["vision"].(bool); ok {
				srv.vision = supported
			}
			if supported, ok := item.Capabilities["tools"].(bool); ok {
				srv.tools = srv.tools && supported
			}
		}
		srv.alias = item.ID
		if item.Context > 0 && item.Context <= 1<<24 {
			srv.ctx = item.Context
			srv.contextEstimated = false
		}
		return true, nil
	}
	return false, nil
}
func (srv *server) loadLemon(ctx context.Context) error {
	res, e := srv.do(ctx, "/v1/load", M{"model_name": srv.managed.tag, "ctx_size": srv.ctx, "save_options": false})
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		out, _ := io.ReadAll(io.LimitReader(res.Body, 768))
		return fmt.Errorf(
			"Lemonade HTTP %d %s",
			res.StatusCode,
			hostenv.SafeLine(strings.ReplaceAll(string(out), srv.key, "[hidden]")),
		)
	}
	return nil
}

func (s *Service) spawnManaged(ctx context.Context, srv *server) error {
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return e
	}
	srv.base = "http://" + listener.Addr().String()
	life, cancel := context.WithCancel(s.ctx)
	srv.cancel = cancel
	cmd, cleanup, e := srv.managed.command(life, srv, listener.Addr().(*net.TCPAddr).Port)
	listener.Close()
	if e != nil {
		cancel()
		return e
	}
	output := s.engineLog(srv)
	cmd.Stdout = output
	cmd.Stderr = cmd.Stdout
	if e = cmd.Start(); e != nil {
		cancel()
		cleanup()
		return e
	}
	srv.pid = cmd.Process.Pid
	s.wg.Go(func() {
		err := cmd.Wait()
		output.flush()
		if srv.engine == engines.Strata && err == nil {
			<-life.Done()
		}
		unexpected := life.Err() == nil
		cancel()
		cleanup()
		if srv.managed.onExit != nil {
			srv.managed.onExit()
		}
		s.mu.Lock()
		s.models = slices.DeleteFunc(s.models, func(v *server) bool { return v == srv })
		close(srv.done)
		s.mu.Unlock()
		if unexpected {
			s.log(fmt.Sprintf("%s 进程退出 %v %s", srv.engine, err, output.message()))
		}
	})
	ready, stop := context.WithTimeout(ctx, 40*time.Minute)
	defer stop()
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	good := false
	defer func() {
		if !good {
			cancel()
			<-srv.done
		}
	}()
	for {
		select {
		case <-ready.Done():
			return ready.Err()
		case <-srv.done:
			return fmt.Errorf("%s 未能启动 %s", srv.engine, output.message())
		case <-ticker.C:
			probe, done := context.WithTimeout(ready, 2500*time.Millisecond)
			ok, e := srv.managedReady(probe)
			done()
			if e != nil {
				return e
			}
			if !ok {
				continue
			}
			if srv.engine == engines.Lemonade {
				if e = srv.loadLemon(ready); e != nil {
					return e
				}
			}
			s.mu.Lock()
			if life.Err() != nil || ready.Err() != nil || s.closing {
				s.mu.Unlock()
				return context.Canceled
			}
			srv.lastUsed = time.Now()
			srv.compute = s.compute
			s.models = append([]*server{srv}, s.models...)
			s.mu.Unlock()
			good = true
			if srv.engine == engines.Strata {
				s.wg.Go(func() { srv.monitorManaged(life) })
			}
			return nil
		}
	}
}

func (srv *server) monitorManaged(ctx context.Context) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	missed := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			probe, done := context.WithTimeout(ctx, 4*time.Second)
			req, _ := http.NewRequestWithContext(probe, "GET", srv.base+"/v1/models", nil)
			req.Header.Set("Authorization", "Bearer "+srv.key)
			res, e := loopback.Do(req)
			if e == nil {
				res.Body.Close()
			}
			if e == nil && res.StatusCode == 200 {
				missed = 0
			} else {
				missed++
			}
			done()
			if missed >= 3 {
				srv.cancel()
				return
			}
		}
	}
}

// Forward only inference arguments. A client must not be able to choose a
// server-side path, custom template, dynamic Python extension or API address.
func (srv *server) managedPayload(body M) (M, error) {
	out := M{}
	for _, k := range strings.Fields("model messages temperature top_p max_tokens max_completion_tokens stream stream_options stop seed presence_penalty frequency_penalty logprobs top_logprobs logit_bias n response_format tools tool_choice parallel_tool_calls reasoning_effort") {
		if v := body[k]; v != nil {
			out[k] = v
		}
	}
	out["model"] = srv.alias
	if srv.engine == engines.VLLM || srv.engine == engines.SGLang {
		for _, k := range []string{"top_k", "min_p", "repetition_penalty"} {
			if body[k] != nil {
				out[k] = body[k]
			}
		}
		if body["repeat_penalty"] != nil {
			out["repetition_penalty"] = body["repeat_penalty"]
		}
		if v, ok := obj(body["chat_template_kwargs"])["enable_thinking"].(bool); ok {
			out["chat_template_kwargs"] = M{"enable_thinking": v}
		}
	}
	for _, msg := range list(out["messages"]) {
		for _, part := range list(obj(msg)["content"]) {
			chunk := obj(part)
			switch str(chunk, "type") {
			case "text":
			case "image_url":
				url := str(obj(chunk["image_url"]), "url")
				if !srv.vision || !strings.HasPrefix(url, "data:image/") || !strings.Contains(url, ";base64,") {
					return nil, errors.New("此引擎仅接受内嵌图片，请检查模型视觉能力")
				}
			default:
				return nil, errors.New("此引擎仅支持文本和内嵌图片")
			}
		}
	}
	return out, nil
}
