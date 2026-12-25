package native

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const draftScope = "@splash-dflash2"

var incompleteDraft = errors.New("DFlash2 草稿目录不完整或 Safetensors 已损坏，请检查配置、分片和权重，原文件已保留")

// Read only the bounded header. A nonempty file may be an LFS pointer or a
// truncated transfer. Splash itself checks the tensors against the target.
func checkDraftTensor(file *os.File, width int, required map[string]bool) error {
	defer file.Close()
	st, e := file.Stat()
	var n uint64
	if e != nil || !st.Mode().IsRegular() || binary.Read(file, binary.LittleEndian, &n) != nil || n == 0 || n > 8<<20 {
		return incompleteDraft
	}
	header := make([]byte, n)
	var raw map[string]json.RawMessage
	if _, e := io.ReadFull(file, header); e != nil || json.Unmarshal(header, &raw) != nil {
		return incompleteDraft
	}
	delete(raw, "__metadata__")
	if len(raw) == 0 {
		return incompleteDraft
	}
	payload := st.Size() - 8 - int64(n)
	var spans [][2]int64
	for name, data := range raw {
		var t struct {
			Offsets []int64 `json:"data_offsets"`
			Shape   []int64
			Dtype   string
		}
		if json.Unmarshal(data, &t) != nil || len(t.Offsets) != 2 || t.Shape == nil {
			return incompleteDraft
		}
		size := map[string]int64{"BF16": 2, "F16": 2, "F32": 4, "U8": 1, "I32": 4}[t.Dtype]
		if size == 0 {
			return incompleteDraft
		}
		for _, d := range t.Shape {
			if d <= 0 || d > payload/size {
				return incompleteDraft
			}
			size *= d
		}
		start, end := t.Offsets[0], t.Offsets[1]
		if start < 0 || end <= start || end > payload || end-start != size {
			return incompleteDraft
		}
		if required[name] {
			if t.Dtype != "BF16" || len(t.Shape) != 1 || t.Shape[0] != int64(width) {
				return incompleteDraft
			}
			delete(required, name)
		}
		spans = append(spans, [2]int64{start, end})
	}
	slices.SortFunc(spans, func(a, b [2]int64) int { return int(a[0] - b[0]) })
	var last int64
	for _, span := range spans {
		if span[0] != last {
			return incompleteDraft
		}
		last = span[1]
	}
	if last != payload {
		return incompleteDraft
	}
	return nil
}

func draftNorms(layers int) map[string]bool {
	required := map[string]bool{"norm.weight": true, "hidden_norm.weight": true}
	for i := 0; i < layers; i++ {
		required[fmt.Sprintf("layers.%d.input_layernorm.weight", i)] = true
	}
	return required
}

func (f splashFamily) checkDirectory(dir string, official bool) (weight, error) {
	if !filepath.IsAbs(dir) {
		return weight{}, errors.New("请指定本地 DFlash2 草稿目录绝对路径，或留空自动匹配")
	}
	cfg := configAt(join(dir, "config.json"))
	if err := f.validateConfig(cfg, official); err != nil {
		return weight{}, err
	}
	draft, ok := checkpointWeight(dir, "custom", "", "")
	if !ok || draft.partial || (draft.format != "safetensors" && draft.format != "mlx") {
		return weight{}, incompleteDraft
	}
	required := draftNorms(num(cfg, "num_hidden_layers"))
	if official && len(f.draftFiles()) == 3 {
		required["mask_embedding"] = true
	}
	var main, shards bool
	for _, p := range draft.parts {
		name := filepath.Base(p)
		switch {
		case name == "mask_embedding.safetensors":
			// This sidecar alone is not a checkpoint.
		case tensorShard.MatchString(name):
			shards = true
		case name == "model.safetensors":
			main = true
		default:
			return weight{}, incompleteDraft
		}
		file, e := os.Open(p)
		if e != nil || checkDraftTensor(file, f.width, required) != nil {
			return weight{}, incompleteDraft
		}
	}
	_, indexErr := os.Stat(join(dir, "model.safetensors.index.json"))
	if len(required) > 0 || (!main && (!shards || indexErr != nil)) {
		return weight{}, incompleteDraft
	}
	return draft, nil
}

func checkStagedDraft(root *os.Root, name string, f splashFamily, config bool, required map[string]bool) error {
	file, e := root.Open(name)
	if e != nil {
		return e
	}
	if !config {
		return checkDraftTensor(file, f.width, required)
	}
	defer file.Close()
	var cfg M
	raw, e := io.ReadAll(io.LimitReader(file, 2<<20))
	if e != nil || json.Unmarshal(raw, &cfg) != nil {
		return incompleteDraft
	}
	if e := f.validateConfig(cfg, true); e != nil {
		return e
	}
	for k := range draftNorms(num(cfg, "num_hidden_layers")) {
		required[k] = true
	}
	if len(f.draftFiles()) == 3 {
		required["mask_embedding"] = true
	}
	return nil
}

// A preview grants no persistent download preference. Bind the next explicit
// load to this family, model and source (including changes of HF endpoint).
func draftApproval(id, repo, source, endpoint string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{id, repo, source, endpoint}, "\x00"))))
}
func (s *Service) previewDraft(id string, f splashFamily, draft weight) M {
	out := M{"family": f.name, "draft_repo": f.repo, "draft_bytes": draft.size, "draft_path": draft.path}
	if draft.path == "" {
		source := s.source()
		endpoint := s.endpoint()
		if source == "modelscope" {
			endpoint = msOrigin + "/models"
		}
		out["draft_source"] = source
		if u, err := url.Parse(endpoint); err == nil {
			out["draft_endpoint"] = u.Scheme + "://" + u.Host
		}
		out["splash_download"] = draftApproval(id, f.repo, source, endpoint)
	}
	return out
}

func (s *Service) acquireDraft(ctx context.Context, job *loading, id string, f splashFamily, approval string) (weight, error) {
	if !s.owner() || ctx.Err() != nil {
		return weight{}, noAccess
	}
	if approval == "" || job.request == "" {
		return weight{}, errors.New("本地缺少配套 DFlash2 草稿，请在模型库或对话中主动加载后重试")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "/", nil)
	o, e := s.modelOrigin(req, f.repo, "")
	if e != nil {
		return weight{}, e
	}
	if approval != draftApproval(id, f.repo, o.source, o.endpoint) {
		return weight{}, errors.New("模型或下载源已变化，请重新确认加载")
	}
	o.mirror = ""
	d, attached, e := s.startDownload(o, f.repo, draftScope, "", "", "splash", "", "", f.draftFiles())
	if e != nil {
		return weight{}, e
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			if !attached {
				d.cancel()
				<-d.done
			}
			return weight{}, ctx.Err()
		case <-ticker.C:
			s.mu.Lock()
			job.progress = M{"phase": "downloading", "file": f.repo, "fraction": float64(d.bytes) / float64(max(1, d.total)), "bytes_loaded": d.bytes, "bytes_total": d.total}
			s.mu.Unlock()
		case <-d.done:
			if d.state == "cancelled" {
				return weight{}, errors.New("DFlash2 下载已取消，再次加载可续传")
			}
			if d.state != "complete" {
				return weight{}, fmt.Errorf("%s 未能下载 %s（仓库可能不存在或来源不支持）。%s。请重试、手动指定目录或自行更改模型源", o.source, f.repo, d.problem)
			}
			if ctx.Err() != nil {
				return weight{}, ctx.Err()
			}
			return f.checkDirectory(filepath.Dir(d.path), true)
		}
	}
}
