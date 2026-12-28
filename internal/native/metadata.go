package native

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
)

// Bound both allocation and work for untrusted GGUF headers. Skip tensor data.
func readHeader(path string) (M, error) {
	return readGGUFHeader(path, nil)
}

func readGGUFHeader(path string, check *splashGGUF) (M, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	limited := &io.LimitedReader{R: f, N: 128 << 20}
	r := bufio.NewReaderSize(limited, 65536)
	read := func(dst any) error { return binary.Read(r, binary.LittleEndian, dst) }
	invalid := errors.New("GGUF 文件头不完整或不受支持")
	var head struct {
		Magic           [4]byte
		Version         uint32
		Tensors, Fields uint64
	}
	if read(&head) != nil || string(head.Magic[:]) != "GGUF" || head.Version < 2 || head.Version > 3 ||
		head.Fields > 100000 ||
		head.Tensors == 0 && (check == nil || check.count == 1 || check.part != 0) {
		return nil, invalid
	}
	if check != nil && (head.Version != 3 || head.Tensors > 16384 || head.Fields > 16384) {
		return nil, invalid
	}
	text := func(save bool) (string, error) {
		var n uint64
		if read(&n) != nil || n > 16<<20 {
			return "", invalid
		}
		if !save {
			_, e := r.Discard(int(n))
			return "", e
		}
		b := make([]byte, n)
		_, e := io.ReadFull(r, b)
		return string(b), e
	}
	info := M{}
	dimensions := map[string]M{}
	save := func(key string, v int) {
		prefix, tail, ok := strings.Cut(key, ".")
		if !ok {
			return
		}
		if dimensions[prefix] == nil {
			dimensions[prefix] = M{}
		}
		dimensions[prefix][tail] = v
	}
	sizes := []int{1, 1, 2, 2, 4, 4, 4, 1, 0, 0, 8, 8, 8}
	keys := make(map[string]bool)
	for range head.Fields {
		key, e := text(true)
		if e != nil {
			return nil, invalid
		}
		if check != nil {
			if keys[key] {
				return nil, invalid
			}
			keys[key] = true
		}
		var kind uint32
		if read(&kind) != nil || kind > 12 {
			return nil, invalid
		}
		if check != nil &&
			(key == "general.alignment" || key == "split.count" || key == "split.no" || key == "split.tensors.count") {
			var v uint32
			switch kind {
			case 2:
				var short uint16
				if read(&short) != nil {
					return nil, invalid
				}
				v = uint32(short)
			case 4, 5:
				if read(&v) != nil {
					return nil, invalid
				}
			default:
				return nil, invalid
			}
			info[key] = int(v)
			continue
		}
		switch kind {
		case 8:
			keep := key == "tokenizer.chat_template" || key == "general.architecture" || key == "general.type" ||
				key == "adapter.type" ||
				check != nil && (key == "tokenizer.ggml.model" || key == "tokenizer.ggml.pre")
			v, e := text(keep)
			if e != nil {
				return nil, invalid
			}
			if keep {
				info[key] = v
			}
		case 9:
			var k uint32
			var n uint64
			if read(&k) != nil || read(&n) != nil || k > 12 || k == 9 || n > 16000000 {
				return nil, invalid
			}
			if key == "tokenizer.ggml.tokens" && k == 8 {
				info["splash_vocab"] = int(n)
			}
			if check != nil &&
				(key == "tokenizer.ggml.token_type" && (k == 4 || k == 5) || key == "tokenizer.ggml.merges" && k == 8) {
				info[key] = int(n)
			}
			if (k == 4 || k == 5) && n > 0 && n <= 256 && strings.Contains(key, ".attention.head_count") {
				vals := make([]uint32, n)
				if read(vals) != nil {
					return nil, invalid
				}
				same := true
				for _, x := range vals {
					if x != vals[0] {
						same = false
					}
				}
				if same {
					save(key, int(vals[0]))
				}
				continue
			}
			if k == 8 {
				for range n {
					if _, e = text(false); e != nil {
						return nil, invalid
					}
				}
			} else if _, e = r.Discard(sizes[k] * int(n)); e != nil {
				return nil, invalid
			}
		case 4:
			var v uint32
			if read(&v) != nil {
				return nil, invalid
			}
			if check != nil && key == "tokenizer.ggml.eos_token_id" {
				info[key] = int(v)
			}
			if _, tail, ok := strings.Cut(key, "."); ok {
				info[tail] = int(v)
				save(key, int(v))
			}
		default:
			if _, e = r.Discard(sizes[kind]); e != nil {
				return nil, invalid
			}
		}
	}
	if check != nil {
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() || !check.valid(r, limited, info, head.Tensors, uint64(st.Size())) {
			return nil, errSplashTarget
		}
	}
	info["splash_dimensions"] = dimensions[str(info, "general.architecture")]
	return info, nil
}

func readBaseGGUF(path string) (M, error) {
	info, err := readHeader(path)
	if info["general.type"] == "adapter" || info["general.type"] == "mmproj" || companion(path) != "" {
		return nil, errors.New("GGUF 附件需要与基础模型一起加载")
	}
	return info, err
}

func estimate(v weight, meta, m M) M {
	n := num(m, "n_ctx")
	if n == 0 {
		n = num(m, "max_seq_length")
	}
	fixed := n > 0
	if !fixed {
		n = window(meta)
	}
	if v.format == "mlx" || v.format == "safetensors" {
		if m["text_precision"] == "int4" && meta["quantized"] != true {
			v.size = v.size/4 + v.size/16
		}
		m = M{"mlx_kv_quant": m["mlx_kv_quant"], "spec_draft_model": m["spec_draft_model"]}
	}
	var draftSize int64
	if v.format == "gguf" {
		var files []string
		if m["disable_vision"] != true {
			files = append(files, sidecar(v.path, "mmproj"))
		}
		if precision := str(m, "engram_precision"); precision != "" {
			files = append(files, engramPath(v.path, precision))
		}
		if draft := str(m, "spec_draft_model"); draft != "" {
			files = append(files, draft)
		}
		args := list(m["llama_extra_args"])
		for i, arg := range args {
			if (arg == "--lora" || arg == "--lora-scaled") && i+1 < len(args) {
				if file, ok := args[i+1].(string); ok {
					files = append(files, file)
				}
			}
		}
		for _, path := range files {
			if st, e := os.Stat(path); e == nil && st.Mode().IsRegular() {
				v.size += st.Size()
				if path == str(m, "spec_draft_model") {
					draftSize = st.Size()
				}
			}
		}
	}
	heads := max(1, num(meta, "attention.head_count"))
	dim := num(meta, "embedding_length") / heads
	if num(meta, "head_dim") > 0 {
		dim = num(meta, "head_dim")
	}
	kvheads := num(meta, "attention.head_count_kv")
	if kvheads == 0 {
		kvheads = heads
	}
	size := 2.0
	if bits, err := strconv.ParseFloat(strings.TrimPrefix(str(m, "mlx_kv_quant"), "tq"), 64); err == nil && bits >= 2 &&
		bits <= 8 {
		size = float64(bits)/8 + 0.0625
	}
	switch str(m, "cache_type_kv") {
	case "f32":
		size = 4
	case "q8_0":
		size = 1.0625
	case "q4_0", "q4_1", "iq4_nl":
		size = 0.6
	case "q5_0", "q5_1":
		size = 0.75
	}
	if num(meta, "attention.head_count") <= 0 || kvheads > 1<<20 || dim > 1<<20 || num(meta, "block_count") > 1<<16 ||
		kvheads < 0 ||
		dim < 0 ||
		num(meta, "block_count") < 0 {
		dim = 0
	}
	kv := int64(
		2 * float64(
			dim,
		) * float64(
			kvheads,
		) * float64(
			num(meta, "block_count"),
		) * float64(
			n,
		) * float64(
			max(1, num(m, "n_parallel")),
		) * size,
	)
	compute := int64(4 * max(512, num(m, "n_ubatch")) * num(meta, "embedding_length") * 4)
	total := v.size + kv + compute
	gpu := total
	if m["gpu_memory_mode"] == "manual" && num(m, "gpu_layers") >= 0 {
		gpu = total * int64(min(num(m, "gpu_layers"), num(meta, "block_count"))) / int64(max(1, num(meta, "block_count")))
	}
	return M{
		"available":          true,
		"weights_bytes":      v.size,
		"kv_bytes":           kv,
		"kv_estimable":       kv > 0,
		"compute_bytes":      compute,
		"total_bytes":        total,
		"gpu_bytes":          gpu,
		"n_ctx":              n,
		"context_is_pinned":  fixed,
		"draft_bytes":        draftSize,
		"drafter_kv_unsized": str(m, "spec_draft_model") != "",
		"adapters_unsized":   len(list(m["llama_extra_args"])) > 0,
	}
}
