package native

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func copyAdapter(ctx context.Context, src, dest string) error {
	cfg := configAt(join(src, "adapter_config.json"))
	if cfg == nil {
		return errors.New("该检查点没有适配器配置")
	}
	weights := "adapter_model.safetensors"
	if cfg["lora_parameters"] != nil {
		weights = "adapters.safetensors"
	}
	if info := configAt(join(src, "unsloth_decision_config.json")); info != nil {
		if info["layout"] != "clef" {
			return errors.New("该决策头请使用合并权重导出")
		}
		for _, name := range []string{"unsloth_decision_config.json", "joint_head_config.json", "joint_head.safetensors"} {
			if err := copyExportFile(ctx, join(src, name), dest); err != nil {
				return err
			}
		}
	}
	for _, name := range []string{"adapter_config.json", weights, "tokenizer.json", "tokenizer.model", "tokenizer_config.json", "special_tokens_map.json", "chat_template.jinja", "vocab.json", "merges.txt", "added_tokens.json", "sentencepiece.bpe.model", "spiece.model", "vocab.txt", "processor_config.json", "preprocessor_config.json", "video_preprocessor_config.json", "image_processor_config.json"} {
		e := copyExportFile(ctx, join(src, name), dest)
		if e != nil && (name == weights || name == "adapter_config.json" || !os.IsNotExist(e)) {
			return e
		}
	}
	return nil
}

// Sentence Transformers stores pooling and normalization outside the encoder
// weights. Preserve the built-in stages without copying arbitrary subtrees.
var encoderStage = regexp.MustCompile(`^[0-9]+_(Pooling|Normalize|Dense|WeightedLayerPooling)$`)

func copyEncoderModules(ctx context.Context, src, dest string) ([]string, error) {
	path := join(src, "modules.json")
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil, nil
	}
	var modules []struct{ Path, Type string }
	if !nonemptyWeight(path) || json.Unmarshal(smallFile(path), &modules) != nil || len(modules) == 0 {
		return nil, errors.New("嵌入模型模块清单无效")
	}
	var files []string
	copyOne := func(dir, file string, optional bool) error {
		name := join(src, dir, file)
		if err := copyExportFile(ctx, name, join(dest, dir)); err != nil {
			if optional && os.IsNotExist(err) {
				return nil
			}
			return err
		}
		files = append(files, filepath.ToSlash(join(dir, file)))
		return nil
	}
	for i, stage := range modules {
		if !strings.HasPrefix(stage.Type, "sentence_transformers.") {
			return nil, errors.New("不支持自定义嵌入模型模块")
		}
		if i == 0 && stage.Path == "" && strings.HasSuffix(stage.Type, ".Transformer") {
			continue
		}
		match := encoderStage.FindStringSubmatch(stage.Path)
		if match == nil || !strings.HasSuffix(stage.Type, "."+match[1]) {
			return nil, errors.New("不支持的嵌入模型模块或路径")
		}
		if err := os.Mkdir(join(dest, stage.Path), 0700); err != nil {
			return nil, err
		}
		if match[1] == "Normalize" {
			continue
		}
		if st, err := os.Lstat(join(src, stage.Path)); err != nil || !st.IsDir() {
			return nil, errors.New("缺少嵌入模型模块目录")
		}
		if err := copyOne(stage.Path, "config.json", false); err != nil {
			return nil, err
		}
		if match[1] != "Pooling" {
			if err := copyOne(stage.Path, "model.safetensors", false); err != nil {
				return nil, err
			}
		}
	}
	for _, file := range []string{"modules.json", "config_sentence_transformers.json", "sentence_bert_config.json"} {
		if err := copyOne("", file, file != "modules.json"); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func copyExportFile(ctx context.Context, src, dest string) error {
	st, e := os.Lstat(src)
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() || st.Size() == 0 && filepath.Ext(src) == ".safetensors" {
		return errors.New("仅允许导出普通文件，且模型权重不能为空")
	}
	in, e := os.Open(src)
	if e != nil {
		return e
	}
	defer in.Close()
	out, e := os.OpenFile(join(dest, filepath.Base(src)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	defer out.Close()
	buf := make([]byte, 1<<20)
	for {
		if e = ctx.Err(); e != nil {
			return e
		}
		n, err := in.Read(buf)
		if n > 0 {
			if _, e = out.Write(buf[:n]); e != nil {
				return e
			}
		}
		if err == io.EOF {
			return out.Sync()
		}
		if err != nil {
			return err
		}
	}
}
func (s *Service) trainingCheckpoints(root string) (M, error) {
	if root == "" {
		root = s.workspaceLocation("fineTunes")
	}
	if !filepath.IsAbs(root) {
		return nil, errors.New("请指定本地训练目录")
	}
	dirs, e := os.ReadDir(root)
	if e != nil && !os.IsNotExist(e) {
		return nil, e
	}
	groups := []M{}
	for _, d := range dirs {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		path := join(root, d.Name())
		cfg := configAt(join(path, "adapter_config.json"))
		items := []M{}
		add := func(dir, name string) {
			if !trainedWeights(dir) {
				return
			}
			if cfg == nil {
				cfg = configAt(join(dir, "adapter_config.json"))
			}
			items = append(items, M{"path": dir, "display_name": name})
		}
		add(path, d.Name())
		subs, _ := os.ReadDir(path)
		for _, sub := range subs {
			if sub.IsDir() && strings.HasPrefix(sub.Name(), "checkpoint-") {
				add(join(path, sub.Name()), sub.Name())
			}
		}
		if len(items) > 0 {
			rank := max(num(cfg, "r"), num(obj(cfg["lora_parameters"]), "rank"))
			peft := str(cfg, "peft_type")
			if cfg["lora_parameters"] != nil {
				peft = "MLX LoRA"
			}
			groups = append(
				groups,
				M{
					"name":         d.Name(),
					"base_model":   cfg["base_model_name_or_path"],
					"peft_type":    peft,
					"is_quantized": cfg["lora_parameters"] != nil && cfg["load_in_4bit"] == true,
					"lora_rank":    rank,
					"checkpoints":  items,
				},
			)
		}
	}
	return M{"models": groups, "outputs_dir": root}, nil
}

func nativeAdapterFormat(path, format string) bool {
	if format == "" {
		return true
	}
	cfg := configAt(join(path, "adapter_config.json"))
	return format == "mlx" && cfg["lora_parameters"] != nil || format == "peft" && cfg["peft_type"] != nil
}

// This allow-list is also the only manifest the publication process receives.
// Check the expected file type, reject symlinks and never include training logs,
// source scripts, credentials, or full weights in an adapter-only publication.
var exportedModel = regexp.MustCompile(`^model(-[0-9]+-of-[0-9]+)?\.safetensors$`)

func exportFiles(folder, kind string, adapterGGUF bool) ([]string, error) {
	entries, e := os.ReadDir(folder)
	if e != nil {
		return nil, e
	}
	var files []string
	var weights, adapter, config, ggufFile bool
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || strings.ContainsAny(name, "*?[]") {
			return nil, errors.New("模型导出目录包含非普通文件")
		}
		switch name {
		case "tokenizer.json",
			"tokenizer.model",
			"tokenizer_config.json",
			"special_tokens_map.json",
			"chat_template.jinja",
			"vocab.json",
			"merges.txt",
			"added_tokens.json",
			"sentencepiece.bpe.model",
			"spiece.model",
			"vocab.txt":
		case "adapter_config.json":
			config = true
		case "adapters.safetensors", "adapter_model.safetensors":
			adapter = true
		case "model.q4nx":
			if kind != "q4nx" {
				continue
			}
			weights = nonemptyWeight(join(folder, name))
		case "preprocessor_config.json",
			"processor_config.json",
			"video_preprocessor_config.json",
			"image_processor_config.json":
		case "unsloth_decision_config.json",
			"joint_head_config.json",
			"joint_head.safetensors",
			"kev_config.json",
			"kev_head.safetensors":
		case "config.json", "generation_config.json", "model.safetensors.index.json", "unsloth_reap.json":
			if kind == "lora" || kind == "diffusion" {
				continue
			}
		default:
			switch {
			case gguf(name):
				ggufFile = true
			case kind == "diffusion" && filepath.Ext(name) == ".safetensors":
				weights = true
			case exportedModel.MatchString(name):
				if kind == "lora" {
					return nil, errors.New("适配器导出中检测到完整模型权重")
				}
				if kind == "gguf" {
					continue
				}
				weights = true
			default:
				continue
			}
		}
		if (gguf(name) || filepath.Ext(name) == ".safetensors") && !nonemptyWeight(join(folder, name)) {
			return nil, errors.New("导出的权重文件为空或不可用")
		}
		files = append(files, name)
	}
	if kind == "lora" && (!config || !adapter || adapterGGUF && !ggufFile) || kind == "gguf" && !ggufFile ||
		kind != "lora" && kind != "gguf" && !weights {
		return nil, errors.New("计算进程未生成所选格式的权重文件")
	}
	return files, nil
}

func (s *Service) inspectExport(r *http.Request, path string) (M, error) {
	var cfg, decision M
	var mlxQ4 bool
	var total int64
	if !filepath.IsAbs(path) {
		var e error
		cfg, e = s.trainingHubConfig(r, path)
		if e != nil {
			return nil, e
		}
	} else {
		ac := configAt(join(path, "adapter_config.json"))
		mlxQ4 = ac["lora_parameters"] != nil && ac["load_in_4bit"] == true
		if d := configAt(join(path, "unsloth_decision_config.json")); d != nil {
			decision = M{"layout": d["layout"], "adapter": ac != nil}
		}
		if base := str(ac, "base_model_name_or_path"); filepath.IsAbs(base) {
			path = base
		}
		cfg = configAt(join(path, "config.json"))
		if layaCheckpoint(path) {
			cfg = configAt(join(path, "encoder", "config.json"))
			decision = M{"layout": "laya", "adapter": false}
		}
		if cfg == nil && ac == nil {
			return nil, errors.New("未找到模型或适配器配置")
		}
		files, _ := os.ReadDir(path)
		for _, entry := range files {
			if exportedModel.MatchString(entry.Name()) {
				if info, e := os.Stat(join(path, entry.Name())); e == nil && info.Mode().IsRegular() {
					total += info.Size()
				}
			}
		}
	}
	first := func(keys ...string) any {
		for _, config := range []M{cfg, obj(cfg["text_config"])} {
			for _, key := range keys {
				if config[key] != nil {
					return config[key]
				}
			}
		}
		return nil
	}
	return M{
		"mlx_4bit":    mlxQ4,
		"decision":    decision,
		"fp16_bytes":  total,
		"num_experts": first("num_experts", "num_local_experts", "n_routed_experts", "moe_num_experts"),
		"top_k":       first("num_experts_per_tok", "top_k", "moe_top_k", "top_k_experts"),
		"n_group":     first("n_group", "num_expert_group"),
		"topk_group":  first("topk_group", "top_k_group"),
	}, nil
}

func layaCheckpoint(dir string) bool {
	if !filepath.IsAbs(dir) || !nonemptyWeight(join(dir, "rl_agent_config.json")) ||
		!nonemptyWeight(join(dir, "model.safetensors")) {
		return false
	}
	for _, name := range []string{"encoder", "tokenizer"} {
		st, err := os.Lstat(join(dir, name))
		if err != nil || !st.IsDir() {
			return false
		}
	}
	return nonemptyWeight(join(dir, "encoder", "config.json")) && nonemptyWeight(join(dir, "tokenizer", "tokenizer.json"))
}

func copyLayaConfig(ctx context.Context, source, dest string) ([]string, error) {
	if !layaCheckpoint(source) {
		return nil, errors.New("Laya 模型缺少编码器或分词器")
	}
	var files []string
	for _, name := range []string{"rl_agent_config.json", "encoder/config.json", "tokenizer/tokenizer.json", "tokenizer/tokenizer_config.json", "tokenizer/vocab.txt", "tokenizer/special_tokens_map.json", "tokenizer/added_tokens.json", "tokenizer/vocab.json", "tokenizer/merges.txt", "tokenizer/tokenizer.model", "tokenizer/spiece.model"} {
		src := join(source, filepath.FromSlash(name))
		if !nonemptyWeight(src) {
			continue
		}
		dir := filepath.Dir(join(dest, filepath.FromSlash(name)))
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		if err := copyExportFile(ctx, src, dir); err != nil {
			return nil, err
		}
		files = append(files, name)
	}
	return files, nil
}
