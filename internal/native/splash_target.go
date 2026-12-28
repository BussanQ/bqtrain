package native

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var errSplashTarget = errors.New("Splash 主模型权重损坏或不完整，请检查分片、索引、张量目录和数据长度")

// Check only bounded headers and file lengths before offering a draft transfer.
// Splash itself validates the architecture and actual tensor contents at load.
type tensorSpan struct{ start, end uint64 }

func validSpans(spans []tensorSpan, size uint64, packed bool) bool {
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	var end uint64
	for _, s := range spans {
		if s.start < end || s.end <= s.start || s.end > size || packed && s.start != end {
			return false
		}
		end = s.end
	}
	return end > 0 && (!packed || end == size)
}

func tensorBytes(unit uint64, dims []uint64, limit uint64) uint64 {
	if unit == 0 {
		return 0
	}
	for _, d := range dims {
		if d == 0 || d > limit/unit {
			return 0
		}
		unit *= d
	}
	return unit
}

// Element counts and byte widths per block from Splash's GgufFile.hpp.
var splashBlocks = map[uint32][2]uint64{
	0: {1, 4}, 1: {1, 2}, 2: {32, 18}, 3: {32, 20}, 6: {32, 22}, 7: {32, 24}, 8: {32, 34}, 9: {32, 36},
	10: {256, 84}, 11: {256, 110}, 12: {256, 144}, 13: {256, 176}, 14: {256, 210}, 15: {256, 292},
	16: {256, 66}, 17: {256, 74}, 18: {256, 98}, 19: {256, 50}, 20: {32, 18}, 21: {256, 110}, 22: {256, 82},
	23: {256, 136}, 24: {1, 1}, 25: {1, 2}, 26: {1, 4}, 27: {1, 8}, 28: {1, 8}, 29: {256, 56}, 30: {1, 2},
	39: {32, 17}, 40: {64, 36}, 42: {64, 18}, 142: {128, 34},
}

type splashGGUF struct {
	part, count, total int
	names              map[string]bool
	headerBytes        int64
	alignment          uint64
}

func splashGGUFMetadata(v weight) (M, error) {
	check := splashGGUF{count: len(v.parts), alignment: 32, names: map[string]bool{}}
	var first M
	for i, path := range v.parts {
		check.part = i
		m, e := readGGUFHeader(path, &check)
		if e != nil {
			return nil, e
		}
		if i == 0 {
			first = m
		}
	}
	if check.total != 0 && check.total != len(check.names) || first["general.type"] == "adapter" ||
		first["general.type"] == "mmproj" ||
		companion(v.path) != "" {
		return nil, errSplashTarget
	}
	return first, nil
}

func (c *splashGGUF) valid(r *bufio.Reader, limited *io.LimitedReader, info M, n, size uint64) bool {
	if n > 1<<20-uint64(len(c.names)) || info["split.no"] != nil && info["split.no"] != c.part {
		return false
	}
	if (c.part == 0 && c.count > 1 || info["split.count"] != nil) && info["split.count"] != c.count {
		return false
	}
	if total, ok := info["split.tensors.count"].(int); ok {
		if total <= 0 || c.total != 0 && c.total != total {
			return false
		}
		c.total = total
	}
	// Subsequent shards inherit the first part's alignment.
	if a, ok := info["general.alignment"].(int); ok && c.part == 0 {
		c.alignment = uint64(a)
	}
	align := c.alignment
	if align < 8 || align > 65536 || align&(align-1) != 0 {
		return false
	}
	read := func(v any) bool { return binary.Read(r, binary.LittleEndian, v) == nil }
	var spans []tensorSpan
	for range n {
		var length, offset uint64
		var rank, kind uint32
		if !read(&length) || length == 0 || length > 1024 {
			return false
		}
		name := make([]byte, length)
		if _, e := io.ReadFull(r, name); e != nil || c.names[string(name)] || !read(&rank) || rank == 0 || rank > 4 {
			return false
		}
		c.names[string(name)] = true
		dims := make([]uint64, rank)
		if !read(dims) || !read(&kind) || !read(&offset) || offset%align != 0 {
			return false
		}
		block := splashBlocks[kind]
		if block[0] == 0 || dims[0]%block[0] != 0 {
			return false
		}
		dims[0] /= block[0]
		length = tensorBytes(block[1], dims, size)
		if length == 0 || offset > size-length {
			return false
		}
		spans = append(spans, tensorSpan{offset, offset + length})
	}
	header := 128<<20 - limited.N - int64(r.Buffered())
	c.headerBytes += header
	start := (uint64(header) + align - 1) &^ (align - 1)
	if c.headerBytes > 256<<20 {
		return false
	}
	if n == 0 {
		return size == uint64(header) || size == start
	}
	return start < size && validSpans(spans, size-start, false)
}

var splashDtypes = map[string]uint64{
	"BOOL": 1, "U8": 1, "I8": 1, "F8_E4M3": 1,
	"U16": 2, "I16": 2, "BF16": 2, "F16": 2, "U32": 4, "I32": 4, "F32": 4, "U64": 8, "I64": 8, "F64": 8,
}

// Splash 1.9.1 install/upstream.py _weight_files chooses the index first.
// The inventory also contains auxiliary files, which alone are not a target.
func checkSplashCheckpoint(v weight, names map[string]bool) error {
	var index struct {
		Weights  map[string]string `json:"weight_map"`
		Metadata struct {
			Total *uint64 `json:"total_size"`
		} `json:"metadata"`
	}
	// Use exact names from the directory, including case on APFS.
	files := make(map[string]bool, len(v.parts))
	for _, part := range v.parts {
		files[filepath.Base(part)] = true
	}
	path := join(v.path, "model.safetensors.index.json")
	if names["model.safetensors.index.json"] {
		if json.Unmarshal(smallFile(path), &index) != nil || len(index.Weights) == 0 {
			return errors.New("请补齐有效的 model.safetensors.index.json 和 weight_map")
		}
		for _, name := range index.Weights {
			if !filepath.IsLocal(name) || filepath.Base(name) != name || !strings.HasSuffix(name, ".safetensors") {
				return errors.New("请检查 model.safetensors.index.json，分片必须是根目录的 Safetensors 文件")
			}
			if !files[name] {
				return fmt.Errorf("请补齐 model.safetensors.index.json 引用的分片 %q", name)
			}
		}
	} else if !files["model.safetensors"] || !names["model.safetensors"] {
		return errors.New("Splash 缺少主权重，请补齐根目录 model.safetensors 或 model.safetensors.index.json 及其引用的分片")
	}
	if v.partial {
		return errSplashTarget
	}
	seen := map[string]bool{}
	var payload, headers uint64
	shards := 0
	for _, p := range v.parts {
		if filepath.Ext(p) != ".safetensors" {
			continue
		}
		shards++
		if shards > 1024 {
			return errSplashTarget
		}
		size := splashShard(p, index.Weights, seen, &headers)
		if size == 0 || payload+size < payload {
			return errSplashTarget
		}
		payload += size
	}
	if payload == 0 || index.Weights != nil && len(index.Weights) != len(seen) ||
		index.Metadata.Total != nil && *index.Metadata.Total != payload {
		return errSplashTarget
	}
	// --language-only excludes the vision tower (VisionPreparation.hpp).
	for tensor := range seen {
		name := strings.TrimPrefix(tensor, "model.")
		if !strings.HasPrefix(name, "vision_tower.") && !strings.HasPrefix(name, "vision_adapter.") &&
			!strings.HasPrefix(name, "vision_projection.") &&
			!strings.HasPrefix(name, "visual.") {
			return nil
		}
	}
	return errors.New("Splash 仅找到视觉权重，请补齐文本主模型分片")
}

func splashShard(path string, weights map[string]string, seen map[string]bool, headers *uint64) uint64 {
	f, e := os.Open(path)
	if e != nil {
		return 0
	}
	defer f.Close()
	st, e := f.Stat()
	var n uint64
	if e != nil || !st.Mode().IsRegular() || binary.Read(f, binary.LittleEndian, &n) != nil || n == 0 || n > 100000000 ||
		int64(n)+8 >= st.Size() {
		return 0
	}
	*headers += n
	if *headers > 256<<20 {
		return 0
	}
	data := make([]byte, n)
	var records map[string]json.RawMessage
	if _, e = io.ReadFull(f, data); e != nil || json.Unmarshal(data, &records) != nil {
		return 0
	}
	size := uint64(st.Size()) - n - 8
	var spans []tensorSpan
	for name, raw := range records {
		if name == "__metadata__" {
			continue
		}
		if len(name) == 0 || len(name) > 1024 || strings.ContainsRune(name, 0) || seen[name] || len(seen) >= 1<<20 ||
			weights != nil && weights[name] != filepath.Base(path) {
			return 0
		}
		seen[name] = true
		var tensor struct {
			Dtype   string
			Shape   []uint64
			Offsets []uint64 `json:"data_offsets"`
		}
		if json.Unmarshal(raw, &tensor) != nil || tensor.Shape == nil || len(tensor.Shape) > 8 ||
			len(tensor.Offsets) != 2 {
			return 0
		}
		start, end := tensor.Offsets[0], tensor.Offsets[1]
		if end <= start || end > size || tensorBytes(splashDtypes[tensor.Dtype], tensor.Shape, size) != end-start {
			return 0
		}
		spans = append(spans, tensorSpan{start, end})
	}
	if !validSpans(spans, size, true) {
		return 0
	}
	return size
}

// GGUF supplies its own tokenizer. Only the first split part holds it.
func checkSplashGGUFTokenizer(info M) error {
	n := num(info, "splash_vocab")
	eos, ok := info["tokenizer.ggml.eos_token_id"].(int)
	if info["tokenizer.ggml.model"] != "gpt2" || str(info, "tokenizer.ggml.pre") == "" || n == 0 ||
		info["tokenizer.ggml.token_type"] != n ||
		info["tokenizer.ggml.merges"] == nil ||
		!ok ||
		eos < 0 ||
		eos >= n ||
		strings.TrimSpace(str(info, "tokenizer.chat_template")) == "" {
		return errors.New("GGUF 首个分片缺少完整的内嵌分词器或聊天模板，请补齐原模型文件")
	}
	return nil
}

// Splash selects literal relative names from Path.rglob, even on a
// case-insensitive filesystem. It does not recurse through directory links.
func splashNames(dir string) map[string]bool {
	entries, _ := os.ReadDir(dir)
	names := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			names[entry.Name()+"/"] = true
		} else {
			names[entry.Name()] = true
		}
	}
	return names
}

// A tokenizer is one set of files. Splash never mixes root and compat files.
func checkSplashTokenizerFiles(dir, template string, names map[string]bool) error {
	path := join(dir, "tokenizer.json")
	const limit = 64 << 20
	bad := fmt.Errorf("请补齐有效的 %s/tokenizer.json", filepath.Base(dir))
	st, e := os.Stat(path)
	if !names["tokenizer.json"] || e != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > limit {
		return bad
	}
	f, e := os.Open(path)
	if e != nil {
		return bad
	}
	defer f.Close()
	raw := make([]byte, st.Size())
	_, e = io.ReadFull(f, raw)
	var tok struct {
		Model struct {
			Type  string
			Vocab json.RawMessage
		}
	}
	if e != nil || json.Unmarshal(raw, &tok) != nil || tok.Model.Type == "" || len(tok.Model.Vocab) <= 2 ||
		string(tok.Model.Vocab) == "null" {
		return bad
	}
	cfg := configAt(join(dir, "tokenizer_config.json"))
	if !names["tokenizer_config.json"] || cfg == nil {
		return errors.New("请在 tokenizer.json 同目录补齐有效的 tokenizer_config.json")
	}
	if template == "" && names["chat_template.jinja"] {
		template = join(dir, "chat_template.jinja")
	}
	if template != "" {
		if strings.TrimSpace(string(smallFile(template))) != "" {
			return nil
		}
	} else if strings.TrimSpace(str(cfg, "chat_template")) != "" || len(list(cfg["chat_template"])) > 0 || len(obj(cfg["chat_template"])) > 0 {
		return nil
	}
	return errors.New("请补齐分词器目录的 chat_template.jinja 或 tokenizer_config.json 中的 chat_template")
}

// Splash 1.9.1 install/families.py QWEN4_TOKENIZER. A tiktoken-only model
// can borrow an offline Transformers tokenizer only for this exact release.
// Read the four files as bytes for identity checks. Never run repository code.
const splashQwenTokenizer = "models--Qwen--Qwen4-35B-A3B/snapshots/c93e56b88723044caa5fb44d752795e41f7a0cc8/tokenizer-compat"

func (s *Service) splashTokenizer(v weight, root map[string]bool) (string, error) {
	if root["tokenizer.json"] {
		return "", checkSplashTokenizerFiles(v.path, "", root)
	}
	compat := join(v.path, "tokenizer-compat")
	if root["tokenizer-compat/"] {
		if names := splashNames(compat); names["tokenizer.json"] {
			return "", checkSplashTokenizerFiles(compat, "", names)
		}
	}
	missing := errors.New("请在主模型根目录或 tokenizer-compat/ 中补齐 tokenizer.json 和 tokenizer_config.json")
	if !root["tiktoken.model"] {
		return "", missing
	}
	family, e := matchSplash(v, nil)
	if e != nil || family.name != "Qwen4-35B-A3B" {
		return "", missing
	}
	for name, sum := range map[string]string{
		"tiktoken.model":        "0962a705e31bbe4a227efd28017240ad97378a5aeb16ea0fa0b818048dda7315",
		"tokenizer_config.json": "905ca410d792e6ac350c8b3047f49ea51ab5e9a2e83f054226a68cf458112d15",
		"tokenization_qwen4.py": "ce4252e2cbc736892abbb28b20270c3aa72246c42699367d926de1128e6eaa18",
		"encoding_qwen4.py":     "65b904c1196040fce39387469b9c94a80d005a031eef441fdcdc282f2ee50ad7",
	} {
		if !root[name] || fmt.Sprintf("%x", sha256.Sum256(smallFile(join(v.path, name)))) != sum {
			return "", fmt.Errorf("Qwen4 分词器文件 %s 缺失或与官方版本不符，请补齐 tokenizer-compat/", name)
		}
	}
	template := join(v.path, "chat_template.jinja")
	if !root["chat_template.jinja"] {
		template = ""
	}
	for _, cache := range s.caches() {
		if !filepath.IsAbs(cache) {
			continue
		}
		dir := join(cache, splashQwenTokenizer)
		if checkSplashTokenizerFiles(dir, template, splashNames(dir)) == nil {
			return dir, nil
		}
	}
	return "", fmt.Errorf("Qwen4 的 tiktoken 需要本地缓存 %s，也可直接在主模型内补齐 tokenizer-compat/", splashQwenTokenizer)
}

// Supply only the release's tokenizer to the isolated offline CLI, without
// forwarding the user's HF_HOME, credentials or other cache entries.
func linkSplashTokenizer(cache, dir string) error {
	dest := join(cache, splashQwenTokenizer)
	if e := os.MkdirAll(dest, 0700); e != nil {
		return e
	}
	for _, name := range []string{"tokenizer.json", "tokenizer_config.json", "chat_template.jinja", "vocab.json", "merges.txt", "added_tokens.json", "special_tokens_map.json"} {
		src := join(dir, name)
		if st, e := os.Stat(src); e != nil || !st.Mode().IsRegular() {
			if name == "tokenizer.json" || name == "tokenizer_config.json" {
				return fmt.Errorf("Qwen4 兼容分词器缺少 %s", name)
			}
			continue
		}
		if e := os.Symlink(src, join(dest, name)); e != nil {
			return e
		}
	}
	return nil
}
