package native

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"bqtrain/internal/engines"
)

func smallFile(path string) []byte {
	st, e := os.Stat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 8<<20 {
		return nil
	}
	f, e := os.Open(path)
	if e != nil {
		return nil
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 8<<20))
	return b
}
func configAt(path string) M {
	var m M
	if json.Unmarshal(smallFile(path), &m) != nil {
		return nil
	}
	return m
}

var mlxLabel = regexp.MustCompile("(?i)(^|[-_./])mlx($|[-_./])")
var tensorShard = regexp.MustCompile(`^(.*)-([0-9]{5})-of-([0-9]{5})\.safetensors$`)

func (v weight) nativeMLX(engine string) bool {
	if v.format == "adapter" {
		_, kind := v.adapterBase()
		return kind == "mlx-lm"
	}
	if engine == "mlx-lm" {
		return v.format == "mlx" || v.format == "safetensors"
	}
	if v.format != "mlx" || engine != "" && engine != "auto" && engine != "mlx" {
		return false
	}
	info, _ := v.metadata()
	return info["vision_config"] != true && info["model_file"] == nil
}

func (srv *server) displayName() string {
	if srv.name != "" {
		return srv.name
	}
	if srv.file == "" {
		return srv.id
	}
	return filepath.Base(srv.file)
}

func visionProjector(path string) bool {
	if path == "" {
		return false
	}
	info, e := readHeader(path)
	return e == nil && (info["general.architecture"] == "clip" || info["general.type"] == "mmproj")
}

// A converted, unquantized checkpoint need not have an MLX directory
// name. Read only the bounded metadata header of its first tensor file.
func tensorFormat(files []string) string {
	for _, name := range files {
		if filepath.Ext(name) != ".safetensors" {
			continue
		}
		f, err := os.Open(name)
		if err != nil {
			return ""
		}
		defer f.Close()
		var length uint64
		if binary.Read(f, binary.LittleEndian, &length) != nil || length == 0 || length > 8<<20 {
			return ""
		}
		var head struct {
			Metadata map[string]string `json:"__metadata__"`
		}
		if json.NewDecoder(io.LimitReader(f, int64(length))).Decode(&head) != nil {
			return ""
		}
		return head.Metadata["format"]
	}
	return ""
}

func (w *weight) classifyCheckpoint(config bool) {
	cfg := configAt(join(w.path, "config.json"))
	if cfg["speculators_model_type"] == "eagle3" || slices.Contains(list(cfg["architectures"]), any("Qwen3DSparkModel")) {
		w.format = "drafter"
		return
	}
	w.splashDraft = encode(cfg["architectures"]) == `["DFlash2DraftModel"]`
	quant := obj(cfg["quantization"])
	if len(quant) == 0 {
		quant = obj(cfg["quantization_config"])
	}
	if config && w.format == "safetensors" && (str(quant, "quant_method") == "mlx" ||
		num(quant, "group_size") > 0 && num(quant, "bits") > 0 && str(quant, "quant_method") == "" && cfg["quantization"] != nil ||
		msPrecision.MatchString(filepath.Base(w.path)) || mlxLabel.MatchString(w.repo+"/"+filepath.Base(w.path)) || w.source == "omlx" || tensorFormat(w.parts) == "mlx") {
		w.format = "mlx"
		if msPrecision.MatchString(filepath.Base(w.path)) {
			w.q = filepath.Base(w.path)
		}
	}
	if config && w.format == "safetensors" &&
		(strings.EqualFold(str(quant, "quant_method"), "exl3") || cfg["exl3"] != nil) {
		w.format = "exl3"
	}
	index := join(w.path, "model.safetensors.index.json")
	if _, err := os.Stat(index); err == nil {
		files := obj(configAt(index)["weight_map"])
		if len(files) == 0 {
			w.partial = true
		}
		seen := map[string]bool{}
		for _, v := range files {
			name, _ := v.(string)
			if seen[name] {
				continue
			}
			seen[name] = true
			if !filepath.IsLocal(name) || filepath.Base(name) != name {
				w.partial = true
				break
			}
			if st, e := os.Stat(join(w.path, name)); e != nil || !st.Mode().IsRegular() || st.Size() == 0 {
				w.partial = true
				break
			}
		}
	}
	groups := map[string]int{}
	for _, path := range w.parts {
		if a := tensorShard.FindStringSubmatch(filepath.Base(path)); a != nil {
			groups[a[1]+":"+a[3]]++
		}
	}
	for _, path := range w.parts {
		if a := tensorShard.FindStringSubmatch(filepath.Base(path)); a != nil {
			count, _ := strconv.Atoi(a[3])
			part, _ := strconv.Atoi(a[2])
			if part < 1 || part > count || count != groups[a[1]+":"+a[3]] {
				w.partial = true
			}
		}
	}
}

func (s *Service) checkpoint(id, q string) (weight, bool) {
	if gguf(id) {
		return weight{}, false
	}
	if filepath.IsAbs(id) {
		base := id
		if strings.HasSuffix(base, ".safetensors") {
			if st, e := os.Stat(base); e != nil || !st.Mode().IsRegular() {
				return weight{}, false
			}
			base = filepath.Dir(base)
		}
		if q != "" && msPrecision.MatchString(q) && filepath.Base(base) != q {
			if v, ok := checkpointWeight(join(base, q), "custom", "", ""); ok {
				return v, true
			}
		}
		if v, ok := checkpointWeight(base, "custom", "", ""); ok && (q == "" || q == v.q) && v.format != "safetensors" {
			return v, true
		}
	}
	for _, v := range s.inventory() {
		if v.format == "gguf" || q != "" && !strings.EqualFold(v.q, q) {
			continue
		}
		if v.path == id || v.repo == id || v.cache == id || snapshotRoot(join(v.path, "config.json")) == id ||
			filepath.IsAbs(id) && v.path == filepath.Dir(id) && strings.HasSuffix(id, ".safetensors") {
			return v, true
		}
	}
	if filepath.IsAbs(id) && q == "" {
		if strings.HasSuffix(id, ".safetensors") {
			id = filepath.Dir(id)
		}
		return checkpointWeight(id, "custom", "", "")
	}
	return weight{}, false
}

// Resolve adapters only against an already present local base. Never let
// an imported adapter implicitly download code or a model during inference.
func (v weight) adapterBase() (string, string) {
	if v.format != "adapter" {
		return "", ""
	}
	cfg := configAt(join(v.path, "adapter_config.json"))
	engine, base, file := "mlx-lm", str(cfg, "model"), "adapters.safetensors"
	if cfg["lora_parameters"] == nil {
		if cfg["peft_type"] != "LORA" || str(cfg, "task_type") != "" && str(cfg, "task_type") != "CAUSAL_LM" {
			return "", ""
		}
		engine, base, file = "transformers", str(cfg, "base_model_name_or_path"), "adapter_model.safetensors"
	}
	if !filepath.IsAbs(base) || base == v.path {
		return "", ""
	}
	if st, e := os.Stat(join(v.path, file)); e != nil || !st.Mode().IsRegular() {
		return "", ""
	}
	return base, engine
}
func (v weight) supportsTextEngine(engine string) bool {
	if v.format == "adapter" {
		_, kind := v.adapterBase()
		return kind == engine && kind != ""
	}
	if engine == "mlx-vlm" {
		return v.format == "mlx" || v.format == "safetensors"
	}
	if engine == "transformers" {
		return v.format == "safetensors"
	}
	return v.nativeMLX(engine)
}

func (v weight) metadata() (M, error) {
	if v.format == "gguf" {
		return readHeader(v.path)
	}
	base, adapterEngine := v.adapterBase()
	if base == "" {
		base = v.path
	}
	cfg := configAt(join(base, "config.json"))
	text := obj(cfg["text_config"])
	if len(text) == 0 {
		text = cfg
	}
	tok := configAt(join(v.path, "tokenizer_config.json"))
	template := str(tok, "chat_template")
	if b := smallFile(join(v.path, "chat_template.jinja")); len(b) > 0 {
		template = string(b)
	}
	info := M{
		"quantized":               len(obj(cfg["quantization_config"])) > 0 || len(obj(cfg["quantization"])) > 0,
		"quant_method":            obj(cfg["quantization_config"])["quant_method"],
		"auto_map":                cfg["auto_map"],
		"adapter_engine":          adapterEngine,
		"tokenizer.chat_template": template,
		"vision_config":           len(obj(cfg["vision_config"])) > 0,
		"model_file":              cfg["model_file"],
		"model_type":              cfg["model_type"],
		"embedding_length":        text["hidden_size"],
		"attention.head_count":    text["num_attention_heads"],
		"attention.head_count_kv": text["num_key_value_heads"],
		"block_count":             text["num_hidden_layers"],
		"head_dim":                text["head_dim"],
	}
	for _, n := range []int{num(text, "max_position_embeddings"), num(text, "n_positions"), num(text, "seq_length"), num(cfg, "max_position_embeddings"), num(tok, "model_max_length")} {
		if n > 0 && n <= 1<<24 {
			info["context_length"] = n
			break
		}
	}
	return info, nil
}

func window(info M) int {
	if n := num(info, "context_length"); n > 0 && n <= 1<<24 {
		return n
	}
	return 4096
}

func templateTools(template string) bool {
	return strings.Contains(template, "tools") && strings.Contains(template, "tool_call")
}

func (s *Service) describe(v weight, row M) M {
	prefs, _ := s.override(v.path, v.q)
	return s.describeWith(v, row, prefs, s.defaultEngine())
}

func (s *Service) describeWith(v weight, row, prefs M, global string) M {
	return s.describeEntry(v, row, prefs, global, false)
}

func (s *Service) describeEntry(v weight, row, prefs M, global string, picker bool) M {
	info, _ := v.metadata()
	row["model_format"] = v.format
	row["context_length"] = window(info)
	row["context_estimated"] = num(info, "context_length") != window(info)
	caps := obj(row["capabilities"])
	caps["quantized"] = info["quantized"] == true
	if v.format == "drafter" || v.format == "decision" {
		caps["can_chat"], caps["can_train"] = false, false
		row["engine"] = "辅助权重"
		if v.format == "decision" {
			row["engine"] = "结构化决策"
			caps["can_train"] = nonemptyWeight(join(v.path, "joint_head.safetensors")) &&
				!nonemptyWeight(join(v.path, "adapter_config.json"))
		}
		row["capabilities"] = caps
		return row
	}
	if v.format == "gguf" {
		caps["can_train"] = s.training.device == "cuda" && !shards.MatchString(v.path)
		if caps["can_train"] == false {
			caps["train_block_reason"] = "GGUF 训练需要 CUDA、Unsloth 和单文件权重"
		}
	}
	choice := chooseEngine(v, info, prefs, global)
	row["engine"] = choice.Engine
	if choice.Reason != "" {
		row["engine_reason"] = choice.Reason
	}
	if choice.Engine == "unsupported" {
		caps["can_chat"] = false
	}
	if v.splashDraft {
		row["engine"] = "DFlash2"
		caps["can_chat"], caps["can_train"] = false, false
	} else if v.format == "gguf" && info["general.type"] == "adapter" {
		row["model_format"] = "adapter"
		caps["can_chat"] = false
		row["engine"] = "llama.cpp · LoRA"
	} else if choice.Engine == "splash" {
		row["engine"] = "splash"
		if n := num(prefs, "max_seq_length"); n > 0 {
			row["context_length"] = n
		}
		caps["tools"] = s.cfg.Tools
		caps["vision"] = false
		row["context_estimated"] = true
	} else if engines.Server(choice.Engine) {
		caps["can_chat"] = true
		caps["vision"] = info["vision_config"] == true && prefs["disable_vision"] != true
		caps["tools"] = s.cfg.Tools && managedParser(choice.Engine, info) != ""
		if v.format == "exl3" {
			caps["can_train"] = false
		}
	} else if choice.Engine == "llama.cpp" {
		caps["vision"] = visionProjector(sidecar(v.path, "mmproj"))
		caps["tools"] = s.cfg.Tools && templateTools(str(info, "tokenizer.chat_template"))
	} else if pythonEngine(choice.Engine) {
		caps["vision"] = info["vision_config"] == true && choice.Engine != "mlx-lm" && prefs["disable_vision"] != true
		caps["tools"] = s.cfg.Tools && templateTools(str(info, "tokenizer.chat_template"))
	}
	caps["supports_vision"] = row["engine"] != "splash" && (caps["vision"] == true || info["vision_config"] == true)
	caps["template_tools"] = templateTools(str(info, "tokenizer.chat_template"))
	if picker && caps["can_chat"] != false {
		row["repo_id"] = v.repo
		row["memory"] = s.pickerMemory(v, info, prefs, choice.Engine)
	}
	row["capabilities"] = caps
	return row
}

func checkMLX(v weight, info, m M) error {
	if v.partial {
		return errors.New("MLX 权重分片不完整")
	}
	if info["model_file"] != nil {
		return errors.New("独立 MLX 禁止自定义模型代码")
	}
	if str(info, "model_type") == "" {
		return errors.New("config.json 缺少 model_type")
	}
	if info["vision_config"] == true && m["engine"] != "transformers" && m["engine"] != "mlx-vlm" {
		return errors.New("请选择 MLX-VLM 或 Transformers 加载视觉模型")
	}
	if m["engine"] == "mlx-vlm" && info["vision_config"] != true {
		return errors.New("MLX-VLM 需要视觉模型")
	}
	if info["vision_config"] == true && len(obj(info["auto_map"])) > 0 && str(info, "model_type") == "" {
		return errReview
	}
	if str(m, "chat_template_override") == "" && str(info, "tokenizer.chat_template") == "" {
		return errors.New("未找到对话模板，请在启动参数指定模板")
	}
	if num(m, "max_seq_length") > window(info) {
		return errors.New("上下文长度超过模型窗口")
	}
	if num(m, "n_parallel") > 1 {
		return errors.New("独立 mlx-lm 每个进程仅支持单路推理")
	}
	return nil
}
