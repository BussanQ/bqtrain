package native

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

// Splash 1.9.1 install/families.py and runtime/model/ModelDescriptor.mm.
// Match sizeDifference's entire signature, never the checkpoint's filename.
// bytes is the published HF component size for the offline preview only.
type splashFamily struct {
	name, repo, gguf, model                      string
	width, layers, vocab, window, heads, kv, dim int
	bytes                                        int64
	mask                                         int
	targetIDs                                    string
}

var splashFamilies = []splashFamily{
	{
		"Qwen3.8-27B",
		"incoai/Qwen3.8-27B-DFlash2",
		"qwen35",
		"qwen3_5_text",
		5120,
		64,
		248320,
		262144,
		24,
		4,
		256,
		3848819135,
		248070,
		"[5,19,33,47,61]",
	},
	{
		"Qwen3.6-35B-A3B",
		"incoai/Qwen3.6-35B-A3B-DFlash2",
		"qwen35moe",
		"qwen3_5_moe_text",
		2048,
		40,
		248320,
		262144,
		16,
		2,
		256,
		1052514747,
		248077,
		"[1,6,11,16,22,27,32,37]",
	},
	{
		"Qwen3.5-122B-A10B / Ornith",
		"incoai/Ornith-1.5-122B-DFlash2",
		"qwen35moe",
		"qwen3_5_moe_text",
		3072,
		48,
		248320,
		262144,
		32,
		2,
		256,
		1860576060,
		248077,
		"[1,7,14,20,26,32,39,45]",
	},
	{
		"Qwen3.8-Flash-Next",
		"incoai/Qwen3.8-Flash-Next-DFlash2",
		"qwen4exp",
		"qwen4_exp_text",
		2560,
		48,
		248320,
		262144,
		24,
		2,
		256,
		1206141244,
		248077,
		"[5,15,25,35,45]",
	},
	{
		"Qwen4-35B-A3B",
		"incoai/Qwen4-35B-A3B-DFlash2",
		"qwen4exp",
		"qwen4_exp_text",
		2048,
		40,
		248320,
		1048576,
		16,
		2,
		256,
		790328400,
		248077,
		"[19,23,27,31,35]",
	},
	{
		"Flint",
		"incoai/Flint-DFlash2",
		"flint",
		"flint",
		2048,
		49,
		150144,
		262144,
		32,
		4,
		128,
		805138758,
		150019,
		"[5,15,26,36,46]",
	},
	{
		"Inkling-2-Mini",
		"incoai/Inkling-2-Mini-DFlash2",
		"inkling2_loop",
		"inkling2_loop_text",
		2304,
		24,
		201024,
		1048576,
		24,
		8,
		128,
		989976927,
		200056,
		"[5,23,41,48]",
	},
	{
		"Muse-Glimmer-1.5-30B",
		"meta-models/Muse-Glimmer-1.5-30B-assistant",
		"muse-glimmer",
		"muse_glimmer_text",
		6656,
		52,
		202048,
		1048576,
		32,
		2,
		128,
		5544329597,
		201818,
		"[1,13,25,37,49]",
	},
}

const oldQwen4Draft = "RadixArk/Qwen4-35B-A3B-Dflash2"

func familyForDraft(repo string) (splashFamily, bool) {
	for _, f := range splashFamilies {
		if f.repo == repo {
			return f, true
		}
	}
	return splashFamily{}, false
}

func splashNumber(m M, k string, n int) bool { return m[k] == n || m[k] == float64(n) }
func matchSplash(v weight, info M) (splashFamily, error) {
	var arch string
	var fields M
	if v.format == "gguf" {
		arch = str(info, "general.architecture")
		// Use only keys under the declared architecture (not e.g. vision).
		g := obj(info["splash_dimensions"])
		layers, mtp := num(g, "block_count"), num(g, "nextn_predict_layers")
		if mtp < 0 || mtp >= layers {
			return splashFamily{}, errors.New("GGUF 层数或 MTP 元数据无效")
		}
		layers -= mtp
		vocab := info["splash_vocab"]
		if arch == "inkling2" || arch == "inkling2_loop" {
			start, end, passes := "loop.start", "loop.end", "loop.count"
			if arch == "inkling2" {
				start, end, passes = "loop.core_start", "loop.core_end", "num_loops"
				layers -= 24
				arch = "inkling2_loop"
			}
			if num(g, start) != 6 || num(g, end) != 18 || num(g, passes) != 3 {
				return splashFamily{}, errors.New("Inkling 2 循环配置不匹配")
			}
			vocab = g["vocab_size"]
		}
		fields = M{
			"hidden_size":             g["embedding_length"],
			"num_hidden_layers":       layers,
			"vocab_size":              vocab,
			"max_position_embeddings": g["context_length"],
			"num_attention_heads":     g["attention.head_count"],
			"num_key_value_heads":     g["attention.head_count_kv"],
			"head_dim":                g["attention.key_length"],
		}
	} else {
		cfg := configAt(join(v.path, "config.json"))
		text := obj(cfg["text_config"])
		fields = maps.Clone(cfg)
		arch = str(cfg, "model_type")
		if arch != "flint" {
			if len(text) == 0 {
				return splashFamily{}, errors.New("Splash 需要主模型 text_config")
			}
			maps.Copy(fields, text)
			if text["model_type"] == nil {
				arch += "_text"
			} else {
				arch = str(text, "model_type")
			}
			if arch == "qwen4_moe_text" {
				arch = "qwen4_exp_text"
			}
			if arch == "inkling2_loop_text" {
				fields["max_position_embeddings"] = fields["model_max_length"]
			}
		}
		if fields["model_file"] != nil || slices.Contains(list(cfg["architectures"]), any("DFlash2DraftModel")) {
			return splashFamily{}, errors.New("请选择原始主模型目录")
		}
	}
	for _, f := range splashFamilies {
		wanted := f.model
		if v.format == "gguf" {
			wanted = f.gguf
		}
		if arch == wanted && splashNumber(fields, "hidden_size", f.width) &&
			splashNumber(fields, "num_hidden_layers", f.layers) && splashNumber(fields, "vocab_size", f.vocab) &&
			splashNumber(
				fields,
				"max_position_embeddings",
				f.window,
			) && splashNumber(fields, "num_attention_heads", f.heads) &&
			splashNumber(fields, "num_key_value_heads", f.kv) && splashNumber(fields, "head_dim", f.dim) {
			return f, nil
		}
	}
	return splashFamily{}, errors.New("Splash 无法精确匹配主模型架构、层数、词表、上下文或注意力参数，未下载草稿")
}

func (f splashFamily) validateConfig(cfg M, official bool) error {
	flash := obj(cfg["dflash_config"])
	layers := f.layers
	if f.gguf == "inkling2_loop" {
		layers = 48
	}
	causal := f.name == "Qwen4-35B-A3B"
	heads, kv := 32, 8
	if causal {
		heads, kv = 16, 2
	}
	if cfg["model_file"] != nil || !slices.Equal(list(cfg["architectures"]), []any{"DFlash2DraftModel"}) ||
		!splashNumber(cfg, "hidden_size", f.width) || !splashNumber(cfg, "vocab_size", f.vocab) ||
		!splashNumber(cfg, "num_attention_heads", heads) || !splashNumber(cfg, "num_key_value_heads", kv) ||
		!splashNumber(
			cfg,
			"head_dim",
			128,
		) || cfg["is_causal"] != causal || num(cfg, "num_hidden_layers") <= 0 || num(cfg, "num_hidden_layers") > 64 ||
		len(list(flash["target_layer_ids"])) == 0 ||
		official && (!splashNumber(flash, "mask_token_id", f.mask) || encode(flash["target_layer_ids"]) != f.targetIDs) ||
		cfg["num_target_layers"] != nil && !splashNumber(cfg, "num_target_layers", layers) ||
		flash["num_target_layers"] != nil && !splashNumber(flash, "num_target_layers", layers) {
		return fmt.Errorf("DFlash2 草稿配置与 %s 不匹配", f.name)
	}
	return nil
}

func (f splashFamily) draftFiles() []string {
	names := []string{"config.json", "model.safetensors"}
	if f.repo == "incoai/Ornith-1.5-122B-DFlash2" {
		names = append(names, "mask_embedding.safetensors")
	}
	return names
}

func (s *Service) localDraft(f splashFamily, manual string) (weight, error) {
	if manual != "" {
		return f.checkDirectory(manual, false)
	}
	repos := []string{f.repo}
	if f.name == "Qwen4-35B-A3B" {
		repos = append(repos, oldQwen4Draft)
	}
	// Inventory includes the active HF snapshot first, other revisions,
	// additional download homes and user-registered local directories.
	inventory := s.inventory()
	// Renamed local directories require the full official draft signature too.
	for _, repo := range append(repos, "") {
		for _, v := range inventory {
			if !v.splashDraft || v.partial || v.format != "safetensors" && v.format != "mlx" {
				continue
			}
			if v.repo != repo && !(v.repo == "" && strings.EqualFold(filepath.Base(v.path), filepath.Base(repo))) {
				continue
			}
			if draft, e := f.checkDirectory(v.path, true); e == nil {
				return draft, nil
			}
		}
	}
	return weight{size: f.bytes}, nil
}
