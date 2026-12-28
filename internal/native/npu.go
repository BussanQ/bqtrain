package native

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"bqtrain/internal/engines"
)

var npuPart = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.+-]{0,127}$`)

type npuModel struct {
	ID         string   `json:"id"`
	Tag        string   `json:"tag"`
	Name       string   `json:"name"`
	Repo       string   `json:"repo"`
	Engine     string   `json:"engine"`
	Family     string   `json:"family"`
	Labels     []string `json:"labels"`
	Size       int64    `json:"size"`
	Context    int      `json:"context"`
	Prefill    int      `json:"prefill"`
	Downloaded bool     `json:"downloaded"`
}

func isNPUChat(labels []string) bool {
	for _, label := range []string{"embeddings", "reranking", "transcription", "realtime-transcription", "decision", "tts", "image", "audio-generation"} {
		if slices.Contains(labels, label) {
			return false
		}
	}
	return true
}
func npuLabels(v any) []string {
	out := []string{}
	for _, x := range list(v) {
		if k, ok := x.(string); ok && npuPart.MatchString(k) {
			out = append(out, k)
		}
	}
	return out
}

// Read only model IDs shipped by the installed runtime. A submitted model
// name cannot provide an arbitrary URL, executable, API endpoint or flag.
func npuCatalog(rt engines.Runtime, data string) []npuModel {
	rows := []npuModel{}
	if rt.ID == engines.FastFlow {
		table := obj(configAt(join(rt.Directory, "model_list.json"))["models"])
		for model, variants := range table {
			if !npuPart.MatchString(model) {
				continue
			}
			for tag, item := range obj(variants) {
				m := obj(item)
				labels := npuLabels(m["label"])
				name := str(m, "name")
				if !npuPart.MatchString(tag) || !npuPart.MatchString(name) ||
					!slices.Contains(list(m["files"]), any("model.q4nx")) ||
					!isNPUChat(labels) {
					continue
				}
				repo, ok := strings.CutPrefix(str(m, "url"), "https://huggingface.co/")
				repo, revision, pinned := strings.Cut(repo, "/resolve/")
				if !ok || !validRepo(repo) || pinned && !npuPart.MatchString(revision) {
					continue
				}
				id := model + ":" + tag
				entry := npuModel{
					ID:      "npu:flm:" + id,
					Tag:     id,
					Engine:  rt.ID,
					Repo:    repo,
					Name:    name,
					Size:    int64(num(m, "size")),
					Context: num(m, "default_context_length"),
					Prefill: num(m, "max_prefill_len"),
					Labels:  labels,
					Family:  str(obj(m["details"]), "family"),
				}
				entry.Downloaded = nonemptyWeight(join(data, "models", name, "model.q4nx"))
				rows = append(rows, entry)
			}
		}
	} else if rt.ID == engines.Lemonade {
		for name, item := range configAt(join(rt.Directory, "resources", "server_models.json")) {
			m := obj(item)
			labels := npuLabels(m["labels"])
			if !npuPart.MatchString(name) || m["recipe"] != "ryzenai-llm" || !validRepo(str(m, "checkpoint")) || !isNPUChat(labels) || !slices.Contains(labels, "chat") {
				continue
			}
			family := "NPU"
			if strings.HasSuffix(name, "-Hybrid") {
				family = "Hybrid"
			} else if !strings.HasSuffix(name, "-NPU") {
				continue
			}
			rows = append(rows, npuModel{ID: "npu:lemonade:" + name, Tag: name, Engine: rt.ID, Name: name, Repo: str(m, "checkpoint"), Family: family, Labels: labels, Size: int64(positiveMetric(m["size"]) * 1e9)})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Tag < rows[j].Tag })
	return rows
}
func (s *Service) npuModels(r *http.Request) (any, error) {
	if r.Method != "GET" || s.member != nil || !s.owner() || location(r.Context()).Remote {
		return nil, noAccess
	}
	store := s.engineStore()
	rows := []npuModel{}
	for _, id := range []string{engines.FastFlow, engines.Lemonade} {
		rt, e := store.Runtime(id)
		if e == nil {
			rows = append(rows, npuCatalog(rt, store.Data(id))...)
		}
	}
	return M{"models": rows}, nil
}

func (p *managedPlan) setupNPU(v weight, m M) error {
	var entry npuModel
	if filepath.IsAbs(v.path) && p.runtime.ID == engines.FastFlow {
		family := str(m, "npu_family")
		if !npuPart.MatchString(family) || !nonemptyWeight(join(v.path, "model.q4nx")) {
			return errors.New("请选择包含 model.q4nx 的本地目录并填写 FastFlowLM 系列标识")
		}
		entry = npuModel{
			ID:      v.path,
			Name:    filepath.Base(v.path),
			Family:  family,
			Context: num(configAt(join(v.path, "config.json")), "max_position_embeddings"),
		}
		p.family = family
		entry.Labels = []string{"vision", "tool-calling"}
	} else {
		for _, row := range npuCatalog(p.runtime, p.data) {
			if row.ID == v.path {
				entry = row
				break
			}
		}
		if entry.ID == "" {
			return errors.New("此模型不在当前 NPU 引擎目录中")
		}
		p.tag = entry.Tag
	}
	length := num(m, "max_seq_length")
	if length == 0 {
		length = entry.Context
	}
	if length <= 0 {
		length = 4096
	}
	p.vision = slices.Contains(entry.Labels, "vision") && m["disable_vision"] != true
	p.info = M{"context_length": length, "vision_config": p.vision, "model_type": entry.Family, "npu": entry}
	if slices.Contains(entry.Labels, "tool-calling") || slices.Contains(entry.Labels, "tools") {
		p.toolParser = "native"
	}
	if p.runtime.ID != engines.FastFlow {
		return nil
	}
	if mode := str(m, "npu_power_mode"); mode != "" && mode != "default" {
		if !slices.Contains([]string{"powersaver", "balanced", "performance", "turbo"}, mode) {
			return errors.New("无效的 NPU 电源模式")
		}
		p.add("--pmode", mode)
	}
	if m["npu_prefill_chunk_len"] != nil {
		if e := validateRange(m, "npu_prefill_chunk_len", 1, 1<<20, true); e != nil {
			return e
		}
		n := num(m, "npu_prefill_chunk_len")
		if n > length || entry.Prefill > 0 && n > entry.Prefill {
			return errors.New("预填充分块不能超过上下文或此模型的上限")
		}
		p.add("--prefill-chunk-len", strconv.Itoa(n))
	}
	if m["npu_img_pre_resize"] != nil {
		if e := validateRange(m, "npu_img_pre_resize", 0, 4, true); e != nil {
			return e
		}
		if !p.vision {
			return errors.New("图像预缩放需要视觉模型")
		}
		p.add("--img-pre-resize", strconv.Itoa(num(m, "npu_img_pre_resize")))
	}
	return nil
}
func (s *Service) npuInference(r *http.Request, path, id, q string, m M) (any, error) {
	if location(r.Context()).Remote || m["task_local_only"] == true || q != "" || m["trust_remote_code"] == true {
		return nil, noAccess
	}
	engine := str(m, "engine")
	store := s.engineStore()
	rt, e := store.Runtime(engine)
	if e != nil {
		return nil, e
	}
	p := managedPlan{runtime: rt, data: store.Data(engine)}
	v := weight{path: id, format: "q4nx", source: "npu"}
	if engine == engines.Lemonade {
		v.format = "onnx"
	}
	if e = p.setupNPU(v, m); e != nil {
		return nil, e
	}
	entry := p.info["npu"].(npuModel)
	v.repo, v.size = entry.Repo, entry.Size
	if p.tag == "" {
		file := filepath.Join(id, "model.q4nx")
		st, e := os.Stat(file)
		if e != nil {
			return nil, e
		}
		v.parts = []string{file}
		v.size = st.Size()
	}
	if v.size < 1 {
		return nil, fmt.Errorf("无法确定 %s 的权重大小", entry.Name)
	}
	if path == "inference/estimate-memory" {
		return managedEstimate(v, p.info, m), nil
	}
	if path == "inference/load" {
		if m["engine_download"] != true {
			return nil, errors.New("请先在本机确认 NPU 引擎使用与模型下载")
		}
		return s.loadNative(r, id, q, m, &v)
	}
	return M{
		"valid":          true,
		"engine":         engine,
		"is_vision":      p.vision,
		"context_length": window(p.info),
		"entry":          entry,
	}, nil
}
