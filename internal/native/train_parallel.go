package native

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

var advancedParallel = []string{"fsdp2", "tp", "pp", "cp", "ep", "custom"}

func isAccelerator(device string) bool {
	return device == "cuda" || device == "rocm" || device == "xpu"
}
func distributedMode(mode string) bool {
	return mode == "ddp" || slices.Contains(advancedParallel, mode)
}
func collective(device string) string {
	switch device {
	case "cuda":
		return "NCCL"
	case "rocm":
		return "RCCL"
	case "xpu":
		return "XCCL"
	default:
		return "Gloo"
	}
}

type parallelLayout struct {
	Spec                                    string
	Data, Tensor, Pipeline, Context, Expert int
	Shard, Interleaved                      bool
}

func parseLayout(mode, spec string, world int) (parallelLayout, error) {
	l := parallelLayout{Data: world, Tensor: 1, Pipeline: 1, Context: 1, Expert: 1}
	if !slices.Contains(advancedParallel, mode) {
		return l, nil
	}
	if world < 2 || world > 1024 {
		return l, errors.New("并行策略需要至少两张可见显卡")
	}
	switch mode {
	case "custom":
		if len(spec) > 512 || strings.TrimSpace(spec) == "" {
			return l, errors.New("请填写并行布局，如 dp=2,tp=2")
		}
	case "fsdp2":
		spec = fmt.Sprintf("dp=%d,fsdp=1", world)
	default:
		spec = fmt.Sprintf("%s=%d", mode, world)
	}
	aliases := map[string]string{
		"pp_size":   "pp",
		"tp_size":   "tp",
		"cp_size":   "cp",
		"ep_size":   "ep",
		"dp_size":   "dp",
		"fsdp_size": "dp_shard",
	}
	options := map[string]string{}
	dims := map[string]int{}
	for _, part := range strings.Split(strings.ReplaceAll(strings.ToLower(spec), ";", ","), ",") {
		k, v, ok := strings.Cut(part, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || v == "" || k == "" {
			return l, errors.New("并行布局需由逗号分隔的键值组成")
		}
		if mapped := aliases[k]; mapped != "" {
			k = mapped
		}
		switch k {
		case "cp_backend":
			if v != "auto" && v != "ring" && v != "ulysses" {
				return l, errors.New("上下文并行支持 auto、ring 和 ulysses")
			}
		case "pp_schedule":
			v = strings.NewReplacer("-", "", "_", "").Replace(v)
			if v != "gpipe" && v != "1f1b" && v != "interleaved1f1b" {
				return l, errors.New("不支持的流水线调度")
			}
			l.Interleaved = v == "interleaved1f1b"
		case "fsdp", "dp", "tp", "pp", "cp", "ep", "dp_shard", "dp_replicate", "pp_microbatches", "pp_stages_per_rank":
			if k == "fsdp" {
				switch v {
				case "true", "on", "yes":
					v = "1"
				case "false", "off", "no":
					v = "0"
				}
			}
			n, e := strconv.Atoi(v)
			if e != nil || n < 1 && !(k == "fsdp" && n == 0) || n > 1024 {
				return l, fmt.Errorf("并行参数 %s 的取值无效", k)
			}
			if k == "fsdp" && n > 1 {
				k = "dp_shard"
			}
			dims[k] = n
			v = strconv.Itoa(n)
		default:
			return l, fmt.Errorf("未知的并行参数 %q", k)
		}
		if _, dup := options[k]; dup {
			return l, fmt.Errorf("重复的并行参数 %s", k)
		}
		options[k] = v
	}
	l.Tensor, l.Pipeline, l.Context, l.Expert = max(
		1,
		dims["tp"],
	), max(
		1,
		dims["pp"],
	), max(
		1,
		dims["cp"],
	), max(
		1,
		dims["ep"],
	)
	model := l.Tensor * l.Pipeline * l.Context
	if world%model != 0 {
		return l, errors.New("显卡数量必须是 TP × PP × CP 的整数倍")
	}
	l.Data = world / model
	if n := dims["dp"]; n > 0 && n != l.Data {
		return l, fmt.Errorf("DP × TP × PP × CP 必须等于选中的 %d 张显卡", world)
	}
	l.Shard = dims["fsdp"] == 1 || dims["dp_shard"] > 1
	if dims["dp_shard"] > 1 && options["fsdp"] == "0" || dims["dp_replicate"] > 1 && l.Shard {
		return l, errors.New("分片和复制维度冲突")
	}
	if dims["dp_replicate"] > 0 || dims["dp_shard"] > 0 {
		if max(1, dims["dp_shard"])*max(1, dims["dp_replicate"]) != l.Data {
			return l, errors.New("数据并行分片数量与所选设备不一致")
		}
	}
	if world%l.Expert != 0 || l.Expert > 1 && (l.Tensor > 1 || l.Pipeline > 1 || l.Shard) {
		return l, errors.New("EP 需整除进程数，且不能与 TP、PP 或 FSDP2 组合")
	}
	if l.Shard && l.Data*l.Context < 2 {
		return l, errors.New("FSDP2 没有可分片的数据并行维度")
	}
	if l.Interleaved && (l.Pipeline < 2 || dims["pp_microbatches"] < l.Pipeline) ||
		!l.Interleaved && dims["pp_stages_per_rank"] > 0 {
		return l, errors.New("交错流水线需设置 pp_schedule=interleaved1f1b 及足够的 pp_microbatches")
	}
	parts := []string{}
	for _, key := range slices.Sorted(maps.Keys(options)) {
		parts = append(parts, key+"="+options[key])
	}
	l.Spec = strings.Join(parts, ",")
	return l, nil
}

func localTrainingInfo(m M) M {
	path := str(m, "model_local_path")
	if path == "" {
		path = str(m, "model_name")
	}
	if !filepath.IsAbs(path) {
		return nil
	}
	return textConfig(configAt(join(path, "config.json")))
}
func expertCount(info M) int {
	return max(num(info, "num_local_experts"), num(info, "num_experts"), num(info, "n_routed_experts"))
}

func (l parallelLayout) validate(info, m M) error {
	if m["fsdp2_row_sharded_embedding"] == true && !l.Shard {
		return errors.New("按行分片嵌入需要 FSDP2")
	}
	if info == nil {
		return nil
	}
	if l.Expert > 1 && (expertCount(info) == 0 || expertCount(info)%l.Expert != 0) {
		return errors.New("EP 需要专家总数可被分组数整除的 MoE 基座")
	}
	if heads := num(info, "num_attention_heads"); heads > 0 && heads%l.Tensor != 0 {
		return errors.New("注意力头数必须能被 TP 整除")
	}
	if layers := num(info, "num_hidden_layers"); layers > 0 && layers < l.Pipeline {
		return errors.New("流水线阶段多于模型层数")
	}
	return nil
}

func trainingParameterCount(info M) int {
	// Estimate the parameter footprint from the checkpoint geometry. This
	// omits activations and runtime workspaces, and is never a hard fit check.
	hidden, layers, ff := num(info, "hidden_size"), num(info, "num_hidden_layers"), num(info, "intermediate_size")
	if hidden <= 0 || layers <= 0 || ff <= 0 {
		return 0
	}
	vocab := float64(num(info, "vocab_size")) * float64(hidden)
	if info["tie_word_embeddings"] != true {
		vocab *= 2
	}
	experts := max(1, expertCount(info))
	attn := 2 + 2*float64(max(1, num(info, "num_key_value_heads")))/float64(max(1, num(info, "num_attention_heads")))
	if num(info, "num_key_value_heads") == 0 {
		attn = 4
	}
	params := vocab + float64(layers)*float64(hidden)*(float64(hidden)*attn+3*float64(ff)*float64(experts))
	if params <= 0 || params > 1<<59 {
		return 0
	}
	return int(math.Ceil(params))
}
func parallelEstimate(info, m M, world int) M {
	params := trainingParameterCount(info)
	if params <= 0 {
		return nil
	}
	bytes := 2.0
	if m["training_type"] == "Full Finetuning" || m["use_lora"] == false {
		bytes = 16
	} else if m["load_in_4bit"] == true {
		bytes = 0.56
	}
	size := math.Ceil(float64(params)*bytes/(1<<30)*100) / 100
	shard := size / float64(max(1, world))
	return M{"required_gb": size, "per_gpu_gb": M{"ddp": size, "cp": size, "fsdp2": shard, "tp": shard, "pp": shard}}
}
