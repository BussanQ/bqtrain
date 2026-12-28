package native

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/disk"
)

type requestMonitor struct {
	sync.Mutex
	items []M
}

func (s *Service) trackRequest(id, endpoint, model string, public bool) func(string, M) {
	mon := &s.requests
	start := time.Now()
	record := M{
		"kind":        "request",
		"endpoint":    endpoint,
		"model":       model,
		"via_api_key": public,
		"status":      "running",
		"started_at":  start.UnixMilli(),
		"id":          id,
	}
	mon.Lock()
	mon.items = append([]M{record}, mon.items[:min(499, len(mon.items))]...)
	mon.Unlock()
	return func(status string, usage M) {
		mon.Lock()
		defer mon.Unlock()
		record["status"] = status
		record["duration_ms"] = time.Since(start).Milliseconds()
		for _, k := range []string{"prompt_tokens", "completion_tokens", "total_tokens"} {
			if usage[k] != nil {
				record[k] = usage[k]
			}
		}
	}
}
func (s *Service) requestLog(r *http.Request, p string) (any, error) {
	id := strings.TrimPrefix(strings.TrimPrefix(p, "inference/monitor"), "/")
	mon := &s.requests
	mon.Lock()
	defer mon.Unlock()
	if r.Method == "DELETE" {
		mon.items = slices.DeleteFunc(
			mon.items,
			func(x M) bool { return (id == "" || id == x["id"]) && x["status"] != "running" },
		)
		return M{"success": true}, nil
	}
	if r.Method != "GET" {
		return nil, pass
	}
	data := []M{}
	active := 0
	for _, v := range mon.items {
		if id != "" && v["id"] == id {
			return maps.Clone(v), nil
		}
		data = append(data, maps.Clone(v))
		if v["status"] == "running" {
			active++
		}
	}
	if id != "" {
		return nil, pass
	}
	return M{"entries": data, "active_requests": active}, nil
}

func (s *Service) desktopSetting(r *http.Request, p string, m M) (M, error) {
	if strings.HasPrefix(p, "settings/embedding-model") {
		return s.embeddingConfig(r, p, m)
	}
	if strings.HasPrefix(p, "settings/caches") {
		return s.cacheSettings(r, p, m)
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	key := "bq_" + strings.TrimPrefix(p, "settings/")
	defaults := M{}
	switch p {
	case "settings/upload-limit", "settings/tool-result-limit":
		field, key, low, hi, initial := "max_upload_size_mb", "max_upload_size_mb", 1, 8192, 500
		if p == "settings/tool-result-limit" {
			limit, locked := s.toolCharLimit(false)
			if r.Method == "PUT" {
				if locked {
					return nil, fmt.Errorf("工具输出限制已由 %s 指定", toolLimitEnv)
				}
				n := num(m, "max_chars")
				if n < minToolChars || n > maxToolChars || m["max_chars"] != float64(n) {
					return nil, errors.New("限制超出范围")
				}
				if e := s.set(toolLimitKey, n); e != nil {
					return nil, e
				}
				limit = n
			}
			return M{
				"max_chars":             limit,
				"default_chars":         defaultToolChars,
				"min_chars":             minToolChars,
				"max_allowed_chars":     maxToolChars,
				"locked_by_environment": locked,
			}, nil
		}
		if r.Method == "PUT" {
			n := num(m, field)
			if n < low || n > hi {
				return nil, errors.New("限制超出范围")
			}
			if e := s.set(key, n); e != nil {
				return nil, e
			}
		}
		return M{
			field:                        s.get(key, initial),
			"min_chars":                  low,
			"max_allowed_chars":          hi,
			"min_upload_size_mb":         low,
			"max_allowed_upload_size_mb": hi,
		}, nil
	case "settings/current-date-prompt":
		defaults = M{"enabled": false}
	case "settings/chat-memory", "settings/chat-system":
		defaults = M{"enabled": false, "text": "", "max_bytes": 32768}
	case "settings/learned-memory":
		key += ":" + r.URL.Query().Get("project_id")
		defaults = M{"enabled": false, "entries": M{}, "revision": 0, "max_bytes": 32768, "used_bytes": 0}
	case "settings/stt-device":
		switch r.Method {
		case "GET":
		case "PUT":
			device := str(m, "device")
			if device != "auto" && device != "cpu" {
				return nil, errors.New("请选择自动选择或仅使用 CPU")
			}
			if err := s.set("bq_stt_device", device); err != nil {
				return nil, err
			}
		default:
			return nil, pass
		}
		return M{"device": s.get("bq_stt_device", "auto"), "locked": false}, nil
	default:
		return nil, pass
	}
	v := obj(s.get(key, defaults))
	if r.Method == "GET" {
		return v, nil
	}
	if r.Method != "PUT" {
		return nil, pass
	}
	if enabled, ok := m["enabled"].(bool); ok {
		v["enabled"] = enabled
	}
	if share, ok := m["share_external"].(bool); ok {
		v["share_external"] = share
	}
	if p == "settings/chat-memory" || p == "settings/chat-system" {
		if p == "settings/chat-system" {
			if _, ok := m["text"].(string); !ok || len(str(m, "text")) > 32768 {
				return nil, errors.New("全局系统提示词不能超过 32 KiB")
			}
		}
		if len(str(m, "text")) > 32768 {
			return nil, errors.New("记忆文本过长")
		}
		v["text"] = str(m, "text")
	}
	if p == "settings/learned-memory" {
		if enabled, ok := m["auto"].(bool); ok {
			v["auto"] = enabled
		}
		if num(v, "revision") != num(m, "revision") {
			return nil, errors.New("内容已变更，请刷新后重试")
		}
		entries := obj(v["entries"])
		origins := obj(v["origins"])
		if m["clear"] == true {
			entries = M{}
			origins = M{}
		} else if k := strings.TrimSpace(str(m, "key")); k != "" {
			delete(origins, k)
			if m["value"] == nil {
				delete(entries, k)
			} else {
				entries[k] = str(m, "value")
			}
		}
		n := len(encode(entries))
		if n > 32768 {
			return nil, errors.New("记忆容量已满")
		}
		v["used_bytes"] = n
		v["entries"] = entries
		v["origins"] = origins
		v["revision"] = num(v, "revision") + 1
	}
	return v, s.set(key, v)
}
func (s *Service) cacheSettings(r *http.Request, p string, m M) (M, error) {
	roots := map[string]string{
		"hf_datasets": "huggingface/datasets",
		"hf_assets":   "huggingface/assets",
		"hf_xet":      "huggingface/xet",
	}
	inventory := []M{}
	results := []M{}
	var total, freed, reclaimable int64
	purge := r.Method == "POST" && p == "settings/caches/purge"
	if purge && s.Busy() {
		return nil, errors.New("请先停止正在执行的本机任务")
	}
	for _, key := range []string{"hf_hub", "hf_datasets", "hf_assets", "hf_xet"} {
		path := join(s.root, roots[key])
		if key == "hf_hub" {
			path = s.cache()
		}
		var size int64
		breakdown := map[string]int64{}
		_ = filepath.WalkDir(path, func(name string, d fs.DirEntry, err error) error {
			if r.Context().Err() != nil {
				return r.Context().Err()
			}
			if err != nil || !d.Type().IsRegular() {
				return nil
			}
			if st, e := d.Info(); e == nil {
				size += st.Size()
				rel, _ := filepath.Rel(path, name)
				sub, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
				breakdown[sub] += st.Size()
			}
			return nil
		})
		if p == "settings/caches/"+key+"/breakdown" {
			return M{"path": path, "sizes": breakdown}, nil
		}
		can := key != "hf_hub"
		if can && purge && slices.Contains(list(m["keys"]), any(key)) {
			home, e := s.openDataFolder("huggingface", false)
			if e == nil {
				e = home.RemoveAll(filepath.Base(path))
				home.Close()
				if e != nil {
					return nil, e
				}
				freed += size
				size = 0
			} else if !os.IsNotExist(e) {
				return nil, e
			}
		}
		row := M{"key": key, "paths": []string{path}, "size_bytes": size, "present": size > 0, "purgeable": can}
		if can {
			reclaimable += size
			row["clear_size_bytes"] = size
		} else {
			row["blocked_reason"] = "请在模型库与数据集页面逐项管理权重和数据文件"
		}
		inventory = append(inventory, row)
		total += size
	}
	v := M{"caches": inventory, "total_bytes": total, "reclaimable_bytes": reclaimable}
	if usage, e := disk.Usage(s.root); e == nil {
		v["free_bytes"] = usage.Free
		v["total_disk_bytes"] = usage.Total
	}
	if purge {
		return M{"inventory": v, "results": results, "freed_bytes": freed}, nil
	}
	return v, nil
}
