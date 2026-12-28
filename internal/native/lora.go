package native

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type residentAdapter struct {
	ID    int     `json:"id"`
	Name  string  `json:"name"`
	Scale float64 `json:"scale"`
	path  string
}

// Persisted versions used one argument per line. Keep that representation,
// but always launch with a single path list. This also supports llama.cpp
// builds whose --lora-scaled flag changed from two arguments to path:scale.
func collectAdapters(srv *server, info, m M) (M, []string, error) {
	options := maps.Clone(m)
	var paths []string
	flags := []any{}
	for args := list(m["llama_extra_args"]); len(args) > 0; {
		flag, _ := args[0].(string)
		n, ok := extras[flag]
		if !ok || len(args) <= n {
			return nil, nil, fmt.Errorf("不允许或不完整的 llama-server 参数 %q", flag)
		}
		if flag != "--lora" && flag != "--lora-scaled" {
			flags = append(flags, args[:n+1]...)
			args = args[n+1:]
			continue
		}
		path, _ := args[1].(string)
		if !filepath.IsAbs(path) || !gguf(path) || strings.ContainsAny(path, ",\r\n\x00") || len(paths) >= 32 {
			return nil, nil, errors.New("请选择至多 32 个本机 GGUF 适配器，路径不能包含逗号或换行")
		}
		path = filepath.Clean(path)
		if slices.Contains(paths, path) {
			return nil, nil, errors.New("不能重复添加适配器")
		}
		metadata, e := readHeader(path)
		if e != nil || metadata["general.type"] != "adapter" || metadata["adapter.type"] != "lora" {
			return nil, nil, fmt.Errorf("%s 不是 GGUF LoRA 适配器", filepath.Base(path))
		}
		if str(info, "general.architecture") != "" && metadata["general.architecture"] != info["general.architecture"] {
			return nil, nil, errors.New("适配器和基座的模型架构不同")
		}
		scale := 1.0
		if n == 2 {
			v, _ := args[2].(string)
			scale, e = strconv.ParseFloat(v, 32)
			if e != nil || math.IsNaN(scale) || math.IsInf(scale, 0) {
				return nil, nil, errors.New("LoRA 强度需要有限数值")
			}
		}
		srv.adapters = append(
			srv.adapters,
			residentAdapter{ID: len(paths), Name: filepath.Base(path), Scale: scale, path: path},
		)
		paths = append(paths, path)
		args = args[n+1:]
	}
	options["llama_extra_args"] = flags
	if len(paths) == 0 {
		return options, nil, nil
	}
	srv.dependencies = append(srv.dependencies, paths...)
	return options, []string{"--lora", strings.Join(paths, ",")}, nil
}

func (srv *server) adapterRPC(ctx context.Context, scales []residentAdapter) ([]residentAdapter, error) {
	if srv.engine != "llama.cpp" || len(srv.adapters) == 0 {
		return nil, noAccess
	}
	endpoint := srv.base + "/lora-adapters"
	call := func(method string, body io.Reader) (*http.Response, error) {
		req, e := http.NewRequestWithContext(ctx, method, endpoint, body)
		if e != nil {
			return nil, e
		}
		req.Header.Set("Authorization", "Bearer "+srv.key)
		req.Header.Set("Content-Type", "application/json")
		res, e := loopback.Do(req)
		if e != nil {
			return nil, e
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			return nil, fmt.Errorf("llama-server 不支持适配器操作（HTTP %d）", res.StatusCode)
		}
		return res, nil
	}
	if scales != nil {
		rows := make([]M, 0, len(scales))
		for _, v := range scales {
			rows = append(rows, M{"id": v.ID, "scale": v.Scale})
		}
		res, e := call("POST", bytes.NewBufferString(encode(rows)))
		if e != nil {
			return nil, e
		}
		res.Body.Close()
	}
	res, e := call("GET", nil)
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	var items []struct {
		ID    int      `json:"id"`
		Scale *float64 `json:"scale"`
		Path  string   `json:"path"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&items) != nil || len(items) != len(srv.adapters) {
		return nil, errors.New("引擎返回的适配器列表不完整")
	}
	values := slices.Clone(srv.adapters)
	for i, v := range items {
		if v.ID != i || v.Scale == nil || filepath.Clean(v.Path) != values[i].path {
			return nil, errors.New("引擎适配器顺序或路径不符")
		}
		values[i].Scale = *v.Scale
	}
	return values, nil
}
func (srv *server) applyAdapters(parent context.Context, next []residentAdapter) error {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	actual, e := srv.adapterRPC(ctx, next)
	if e != nil {
		return e
	}
	srv.adapters = actual
	srv.adapterVersion = randomID()
	for i, v := range actual {
		if math.Abs(v.Scale-next[i].Scale) > max(1., math.Abs(next[i].Scale))*1e-5 {
			return errors.New("部分 LoRA 强度与请求不符，请刷新查看实际结果")
		}
	}
	return nil
}

func (s *Service) adapterSettings(r *http.Request, m M) (any, error) {
	if r.Method != "PUT" || !s.owner() || s.member != nil || location(r.Context()).Remote ||
		r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	// Do not admit a request in the middle of a global adapter change. The
	// RPC is bounded and addresses only the already-authorized local child.
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, srv := range s.models {
		if srv.publicID() != str(m, "id") || srv.pid != num(m, "pid") || srv.stopping || srv.engine != "llama.cpp" {
			continue
		}
		if s.inUse(srv) != 0 || s.loading != nil {
			return nil, errors.New("模型正在使用，请等待完成后再切换 LoRA")
		}
		if len(srv.adapters) == 0 || str(m, "version") != srv.adapterVersion {
			return nil, errors.New("适配器状态已改变，请先刷新")
		}
		rows := list(m["adapters"])
		if len(rows) != len(srv.adapters) {
			return nil, noAccess
		}
		next := slices.Clone(srv.adapters)
		for i, row := range rows {
			item := obj(row)
			n, ok := item["scale"].(float64)
			if !ok || math.Abs(n) > math.MaxFloat32 || len(item) != 2 || item["id"] != float64(i) {
				return nil, noAccess
			}
			next[i].Scale = n
		}
		if e := srv.applyAdapters(r.Context(), next); e != nil {
			// A disconnected client can lose the response after a successful
			// change. Re-read before allowing another edit.
			ctx, stop := context.WithTimeout(s.ctx, 2*time.Second)
			defer stop()
			if current, err := srv.adapterRPC(ctx, nil); err == nil {
				srv.adapters = current
				srv.adapterVersion = randomID()
			} else {
				srv.stop()
			}
			return nil, e
		}
		return M{"adapters": slices.Clone(srv.adapters), "version": srv.adapterVersion}, nil
	}
	return nil, errors.New("驻留进程已改变，请刷新后重试")
}
