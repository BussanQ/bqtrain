package native

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/mem"
)

// The worker only receives offsets derived from the selected local checkpoint.
// Neither launch profiles nor API clients can supply paths or tensor ranges.
type mlxSpan struct {
	File   string  `json:"file"`
	Offset int64   `json:"offset"`
	Stride int64   `json:"stride,omitempty"`
	Shape  []int64 `json:"shape"`
	Dtype  string  `json:"dtype"`
	bytes  int64
}
type mlxBank struct {
	Kind   string             `json:"kind"`
	Keep   int64              `json:"keep"`
	Fields map[string]mlxSpan `json:"fields"`
}
type mlxPlan struct {
	Banks     map[string]*mlxBank `json:"banks,omitempty"`
	Prefill   string              `json:"prefill,omitempty"`
	Block     int                 `json:"block,omitempty"`
	Verify    bool                `json:"verify,omitempty"`
	Preserve  bool                `json:"preserve,omitempty"`
	Offloaded int64               `json:"offloaded_bytes"`
	Scratch   int64               `json:"scratch_bytes"`
}
type mlxInventory struct {
	banks               map[string]*mlxBank
	int8Bytes, aneBytes int64
}

var errMLXHeader = errors.New("无法安全读取 MLX 权重分片的张量布局")

func mlxRatio(v any) (float64, bool) {
	switch x := v.(type) {
	case nil:
		return 0, true
	case string:
		switch x {
		case "auto":
			return -1, true
		case "off":
			return 0, true
		}
	case float64:
		return x, x >= 0 && x <= 1
	case int:
		return float64(x), x == 0 || x == 1
	}
	return 0, false
}
func validateMLXFlags(m M) error {
	for _, k := range []string{"mlx_fast_verify", "mlx_ane_prefill", "mlx_int8_prefill", "mlx_preserve_dtype"} {
		if _, ok := m[k].(bool); m[k] != nil && !ok {
			return fmt.Errorf("%s 需要布尔值", k)
		}
	}
	for _, k := range []string{"mlx_ple_offload", "mlx_expert_offload"} {
		if _, ok := mlxRatio(m[k]); !ok {
			return errors.New("MLX 按需读取比例须为 auto、off 或 0 到 1 的数字")
		}
	}
	if m["mlx_int8_prefill"] == true && m["mlx_ane_prefill"] == true {
		return errors.New("INT8 和 ANE 预填充只能启用一项")
	}
	if m["mlx_preserve_dtype"] == true && str(m, "text_precision") != "" && str(m, "text_precision") != "stored" {
		return errors.New("保留原始精度时不能转换权重")
	}
	return nil
}

func (inv *mlxInventory) register(path, kind, field string, span mlxSpan) error {
	bank := inv.banks[path]
	if bank == nil {
		bank = &mlxBank{Kind: kind, Fields: map[string]mlxSpan{}}
		inv.banks[path] = bank
	}
	if _, dup := bank.Fields[field]; dup {
		return errMLXHeader
	}
	bank.Fields[field] = span
	return nil
}

func (inv *mlxInventory) scan(file string, budget *int64, modelType string) error {
	f, err := os.Open(file)
	if err != nil {
		return errMLXHeader
	}
	defer f.Close()
	st, err := f.Stat()
	var length int64
	if err != nil || !st.Mode().IsRegular() || binary.Read(f, binary.LittleEndian, &length) != nil || length <= 0 || length > 16<<20 || length > *budget || length > st.Size()-8 {
		return errMLXHeader
	}
	*budget -= length
	header := make([]byte, length)
	if _, err = f.ReadAt(header, 8); err != nil {
		return errMLXHeader
	}
	var entries map[string]json.RawMessage
	if json.Unmarshal(header, &entries) != nil {
		return errMLXHeader
	}
	// Reject overlapping tensors before using any ranges to reduce the RAM estimate.
	var ranges [][2]int64
	for name, raw := range entries {
		if name == "__metadata__" {
			continue
		}
		var t struct {
			Shape   []int64
			Dtype   string
			Offsets []int64 `json:"data_offsets"`
		}
		if len(name) > 1024 || json.Unmarshal(raw, &t) != nil || len(t.Offsets) != 2 || len(t.Shape) > 16 {
			return errMLXHeader
		}
		start, end := t.Offsets[0], t.Offsets[1]
		if start < 0 || end < start || end > st.Size()-8-length {
			return errMLXHeader
		}
		if start == end {
			continue
		}
		ranges = append(ranges, [2]int64{start, end})
		width := map[string]int64{"U32": 4, "BF16": 2, "F16": 2, "F32": 4, "U8": 1}[t.Dtype]
		if width == 0 || len(t.Shape) == 0 {
			continue
		}
		for _, dim := range t.Shape {
			if dim <= 0 || dim > (end-start)/width {
				return errMLXHeader
			}
			width *= dim
		}
		if width != end-start {
			return errMLXHeader
		}
		i := strings.LastIndexByte(name, '.')
		if i <= 0 {
			continue
		}
		path, field := name[:i], name[i+1:]
		span := mlxSpan{File: filepath.Base(file), Offset: 8 + length + start, Shape: t.Shape, Dtype: t.Dtype, bytes: width}
		// Each fused expert contains two contiguous projections. Keep the
		// original byte stride across experts when paging either half.
		if len(t.Shape) == 3 && strings.HasSuffix(path, ".experts") && (field == "gate_up_proj" || field == "down_proj") {
			target := strings.TrimSuffix(path, ".experts") + ".switch_mlp."
			if strings.HasPrefix(modelType, "gemma4") {
				target = path + ".switch_glu."
			}
			if field == "gate_up_proj" {
				if t.Shape[1]%2 != 0 {
					return errMLXHeader
				}
				span.Stride = width / t.Shape[0]
				span.Shape[1] /= 2
				span.bytes /= 2
				if err := inv.register(target+"gate_proj", "expert", "weight", span); err != nil {
					return err
				}
				span.Offset += span.Stride / 2
				field = "up_proj"
			}
			if err := inv.register(target+field, "expert", "weight", span); err != nil {
				return err
			}
			continue
		}
		var kind string
		switch {
		case strings.HasSuffix(path, ".embed_tokens_per_layer") || path == "embed_tokens_per_layer":
			kind = "ple"
		case strings.Contains(path, ".switch_mlp.") || strings.Contains(path, ".experts.switch_glu."):
			kind = "expert"
		case field == "weight" && len(t.Shape) == 2 && strings.Contains(path, ".layers.") && strings.HasSuffix(path, "_proj"):
			// Dense projections only. Packed weights expand when preparing FP16.
			if t.Shape[1]%64 == 0 && (t.Dtype == "BF16" || t.Dtype == "F16" || t.Dtype == "F32") {
				inv.int8Bytes += t.Shape[0] * t.Shape[1] * 18 / 16
			}
			if strings.HasSuffix(path, ".mlp.gate_proj") || strings.HasSuffix(path, ".mlp.up_proj") || strings.HasSuffix(path, ".mlp.down_proj") {
				inv.aneBytes += t.Shape[0] * t.Shape[1] * 2
			}
			continue
		default:
			continue
		}
		if field != "weight" && field != "scales" && field != "biases" && field != "bias" {
			continue
		}
		if err := inv.register(path, kind, field, span); err != nil {
			return err
		}
	}
	slices.SortFunc(ranges, func(a, b [2]int64) int { return cmp.Compare(a[0], b[0]) })
	for i := 1; i < len(ranges); i++ {
		if ranges[i][0] < ranges[i-1][1] {
			return errMLXHeader
		}
	}
	return nil
}

func inspectMLX(v weight, info M) (mlxInventory, error) {
	inv := mlxInventory{banks: map[string]*mlxBank{}}
	budget := int64(64 << 20)
	for _, file := range v.parts {
		if filepath.Ext(file) != ".safetensors" || !strings.HasPrefix(filepath.Base(file), "model") || filepath.Dir(file) != v.path {
			continue
		}
		if e := inv.scan(file, &budget, str(info, "model_type")); e != nil {
			return inv, e
		}
	}
	for name, bank := range inv.banks {
		w := bank.Fields["weight"]
		if (bank.Kind == "expert" && len(w.Shape) != 3) || (bank.Kind == "ple" && len(w.Shape) != 2) {
			delete(inv.banks, name)
			continue
		}
		if w.Dtype == "U32" && bank.Fields["scales"].bytes == 0 {
			delete(inv.banks, name)
			continue
		}
		for _, span := range bank.Fields {
			if span.Shape[0] != w.Shape[0] {
				return inv, errMLXHeader
			}
		}
	}
	switch str(info, "model_type") {
	case "llama", "qwen2", "qwen3", "mistral":
	default:
		inv.aneBytes = 0
	}
	if info["quantized"] == true {
		inv.aneBytes = 0
	}
	return inv, nil
}

func (inv mlxInventory) bytes(kind string) int64 {
	var total int64
	for _, b := range inv.banks {
		if b.Kind == kind {
			for _, s := range b.Fields {
				total += s.bytes
			}
		}
	}
	return total
}

// Auto first pages rarely used vocabulary rows, then experts. Leave room for
// the OS, KV cache and live projection buffers. Explicit fractions take priority.
func (inv mlxInventory) plan(m M, size, available int64) (*mlxPlan, error) {
	p := &mlxPlan{Banks: map[string]*mlxBank{}, Preserve: m["mlx_preserve_dtype"] == true, Verify: m["mlx_fast_verify"] == true}
	if m["mlx_int8_prefill"] == true {
		if inv.int8Bytes == 0 {
			return nil, errors.New("没有可用于 INT8 预填充的浮点投影层")
		}
		p.Prefill, p.Block, p.Scratch = "int8", 512, inv.int8Bytes
	}
	if m["mlx_ane_prefill"] == true {
		if inv.aneBytes == 0 {
			return nil, errors.New("ANE 需要受支持的浮点 SwiGLU 文本模型")
		}
		p.Prefill, p.Block, p.Scratch = "ane", 128, inv.aneBytes
	}
	for _, auto := range []bool{false, true} {
		for _, kind := range []string{"ple", "expert"} {
			ratio, _ := mlxRatio(m["mlx_"+kind+"_offload"])
			if ratio == 0 || auto != (ratio < 0) {
				continue
			}
			capacity := inv.bytes(kind)
			if auto {
				need := size + p.Scratch - p.Offloaded - available*3/4
				if need <= 0 || capacity == 0 || available <= 0 {
					continue
				}
				ratio = min(1, float64(need)/float64(capacity))
			} else if capacity == 0 {
				return nil, fmt.Errorf("模型缺少可按需读取的 %s 张量", kind)
			}
			var peak int64
			for path, bank := range inv.banks {
				if bank.Kind != kind {
					continue
				}
				rows := bank.Fields["weight"].Shape[0]
				cold := min(rows, int64(math.Ceil(float64(rows)*ratio)))
				entry := *bank
				entry.Keep = rows - cold
				p.Banks[path] = &entry
				var bytes int64
				for _, span := range bank.Fields {
					bytes += span.bytes / rows * cold
				}
				p.Offloaded += bytes
				// One prompt can hit every expert in a layer. Avoid counting the whole
				// paged portion as free even when all weights are on disk.
				if kind == "expert" {
					peak = max(peak, bytes)
				} else {
					peak = max(peak, bytes/cold*min(cold, 2048))
				}
			}
			p.Scratch += peak
		}
	}
	return p, nil
}

func planMLX(v weight, info, m M) (*mlxPlan, error) {
	if e := validateMLXFlags(m); e != nil {
		return nil, e
	}
	if m["mlx_fast_verify"] == true && strings.TrimSpace(str(m, "spec_draft_model")) == "" {
		return nil, errors.New("快速验证需要本地草稿模型")
	}
	ple, _ := mlxRatio(m["mlx_ple_offload"])
	moe, _ := mlxRatio(m["mlx_expert_offload"])
	pre := m["mlx_int8_prefill"] == true || m["mlx_ane_prefill"] == true
	if v.format == "adapter" || str(m, "text_precision") == "int4" {
		if ple > 0 || moe > 0 || pre {
			return nil, errors.New("适配器和加载时 4 位量化不支持按需读取或预填充加速")
		}
		ple, moe = 0, 0
	}
	if !pre && ple == 0 && moe == 0 && m["mlx_fast_verify"] != true && m["mlx_preserve_dtype"] != true {
		return nil, nil
	}
	var free int64
	if vm, e := mem.VirtualMemory(); e == nil {
		free = int64(vm.Available)
	}
	size := int64(num(estimate(v, info, m), "total_bytes"))
	var inv mlxInventory
	if pre || ple > 0 || moe > 0 || ((ple < 0 || moe < 0) && free > 0 && size > free*3/4) {
		var err error
		inv, err = inspectMLX(v, info)
		if err != nil {
			return nil, err
		}
	}
	plan, err := inv.plan(m, size, free)
	if err == nil && len(plan.Banks) == 0 && plan.Prefill == "" && !plan.Verify && !plan.Preserve {
		return nil, nil
	}
	return plan, err
}

func applyMLXEstimate(quote M, opts M) {
	p, _ := opts["acceleration"].(*mlxPlan)
	if p == nil {
		return
	}
	saved := min(p.Offloaded, int64(num(quote, "weights_bytes")))
	quote["mlx_offload_bytes"], quote["mlx_scratch_bytes"] = saved, p.Scratch
	quote["weights_bytes"] = int64(num(quote, "weights_bytes")) - saved
	quote["compute_bytes"] = int64(num(quote, "compute_bytes")) + p.Scratch
	for _, k := range []string{"total_bytes", "gpu_bytes"} {
		quote[k] = int64(num(quote, k)) - saved + p.Scratch
	}
}

func mlxModules(ctx context.Context, python string) (bool, bool) {
	apple := runtime.GOOS == "darwin" && runtime.GOARCH == "arm64"

	mlx, coreml := false, false
	if apple && checkPython(python) == nil {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, python, "-IB", "-c", `from importlib.util import find_spec
import platform
for k in ("mlx","mlx_lm","numpy","coremltools"):
    if k == "coremltools" and int(platform.mac_ver()[0].split(".")[0]) < 13: continue
    if find_spec(k): print(k)`)
		cmd.Env = mlxEnv()
		if out, err := cmd.Output(); err == nil {
			modules := strings.Fields(string(out))
			mlx = slices.Contains(modules, "mlx") && slices.Contains(modules, "mlx_lm") && slices.Contains(modules, "numpy")
			coreml = slices.Contains(modules, "coremltools")
		}
	}
	return mlx, coreml
}

func checkANE(ctx context.Context, py string, opts M) error {
	if p, ok := opts["acceleration"].(*mlxPlan); ok && p.Prefill == "ane" {
		if _, coreml := mlxModules(ctx, py); !coreml {
			return errors.New("ANE 预填充需要 macOS 13 或更高版本和 coremltools")
		}
	}
	return nil
}

func (s *Service) mlxFeatures(r *http.Request, m M) (M, error) {
	if !s.owner() || s.member != nil || r.Method != "POST" || r.Context().Value(limitedRemoteKey{}) != nil {
		return nil, noAccess
	}
	v, ok := s.checkpoint(str(m, "model_path"), str(m, "gguf_variant"))
	if !ok || v.partial || !v.supportsTextEngine("mlx-lm") {
		return nil, errors.New("请选择完整的本地 MLX 文本模型")
	}
	info, e := v.metadata()
	if e != nil || info["vision_config"] == true || info["model_file"] != nil {
		return nil, errors.New("请选择完整的本地 MLX 文本模型")
	}
	inv, e := inspectMLX(v, info)
	if e != nil {
		return nil, e
	}
	mlx, coreml := mlxModules(r.Context(), s.mlxPython())
	enabled := v.format != "adapter" && str(m, "text_precision") != "int4"
	result := M{}
	add := func(key string, available bool, reason string) {
		if !mlx {
			available, reason = false, "需要 Apple Silicon 和独立的 mlx-lm 环境"
		}
		if available {
			reason = ""
		}
		result[key] = M{"available": available, "reason": reason}
	}
	add("mlx_ple_offload", enabled && inv.bytes("ple") > 0, "需要按层嵌入表")
	add("mlx_expert_offload", enabled && inv.bytes("expert") > 0, "需要堆叠的 MoE 专家权重")
	add("mlx_int8_prefill", enabled && inv.int8Bytes > 0, "需要输入维度为 64 倍数的浮点投影层")
	add("mlx_ane_prefill", enabled && inv.aneBytes > 0 && coreml, "需要浮点 SwiGLU 模型和 coremltools")
	draft, draftErr := s.mlxDraft(m)
	add("mlx_fast_verify", draft != nil && draftErr == nil, "请指定词表一致的草稿模型")
	return result, nil
}
