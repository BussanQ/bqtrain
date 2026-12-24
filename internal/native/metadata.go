package native

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"strings"
)

// Bound both allocation and work for untrusted GGUF headers. Skip tensor data.
func readHeader(path string) (M, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	r := bufio.NewReaderSize(io.LimitReader(f, 128<<20), 65536)
	read := func(dst any) error { return binary.Read(r, binary.LittleEndian, dst) }
	invalid := errors.New("GGUF 文件头不完整或不受支持")
	var head struct {
		Magic           [4]byte
		Version         uint32
		Tensors, Fields uint64
	}
	if read(&head) != nil || string(head.Magic[:]) != "GGUF" || head.Version < 2 || head.Version > 3 || head.Fields > 100000 || head.Tensors == 0 {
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
	sizes := []int{1, 1, 2, 2, 4, 4, 4, 1, 0, 0, 8, 8, 8}
	for range head.Fields {
		key, e := text(true)
		if e != nil {
			return nil, invalid
		}
		var kind uint32
		if read(&kind) != nil || kind > 12 {
			return nil, invalid
		}
		switch kind {
		case 8:
			keep := key == "tokenizer.chat_template" || key == "general.architecture"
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
			if _, tail, ok := strings.Cut(key, "."); ok {
				info[tail] = int(v)
			}
		default:
			if _, e = r.Discard(sizes[kind]); e != nil {
				return nil, invalid
			}
		}
	}
	return info, nil
}

func estimate(v weight, meta, m M) M {
	n := num(m, "n_ctx")
	fixed := n > 0
	if !fixed {
		n = num(meta, "context_length")
		if n == 0 {
			n = 4096
		}
	}
	heads := max(1, num(meta, "attention.head_count"))
	dim := num(meta, "embedding_length") / heads
	kvheads := num(meta, "attention.head_count_kv")
	if kvheads == 0 {
		kvheads = heads
	}
	size := 2.0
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
	kv := int64(float64(2*dim*kvheads*num(meta, "block_count")*n*max(1, num(m, "n_parallel"))) * size)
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
		"drafter_kv_unsized": str(m, "spec_draft_model") != "",
		"adapters_unsized":   len(list(m["llama_extra_args"])) > 0,
	}
}
