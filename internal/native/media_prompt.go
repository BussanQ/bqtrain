package native

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type promptFragment struct {
	Text   string  `json:"text,omitempty"`
	Weight float64 `json:"weight"`
	Break  bool    `json:"break,omitempty"`
}

// Parentheses strengthen a span, square brackets weaken it. Keep plain text
// on the pipeline's normal encoder path when it fits one token window.
func parseVisualPrompt(src string) ([]promptFragment, error) {
	var pieces []promptFragment
	var run strings.Builder
	type scope struct {
		left rune
		from int
	}
	var scopes []scope
	flush := func() {
		if run.Len() > 0 {
			pieces = append(pieces, promptFragment{Text: run.String(), Weight: 1})
			run.Reset()
		}
	}
	apply := func(weight float64) {
		flush()
		start := scopes[len(scopes)-1].from
		scopes = scopes[:len(scopes)-1]
		for i := start; i < len(pieces); i++ {
			pieces[i].Weight *= weight
		}
	}
	text := []rune(src)
	for i := 0; i < len(text); i++ {
		ch := text[i]
		if len(pieces) > 512 || len(scopes) > 24 {
			return nil, errors.New("提示词分段或嵌套过多")
		}
		switch ch {
		case '\\':
			if i+1 < len(text) && strings.ContainsRune("()[]:\\", text[i+1]) {
				i++
				ch = text[i]
			}
		case '(', '[':
			flush()
			scopes = append(scopes, scope{ch, len(pieces)})
			continue
		case ')', ']':
			if len(scopes) > 0 {
				top := scopes[len(scopes)-1].left
				if top == '(' && ch == ')' {
					apply(1.1)
					continue
				}
				if top == '[' && ch == ']' {
					apply(1 / 1.1)
					continue
				}
			}
		case ':':
			if len(scopes) > 0 && scopes[len(scopes)-1].left == '(' {
				k := i + 1
				for k < len(text) && k-i < 24 && strings.ContainsRune("0123456789+-. ", text[k]) {
					k++
				}
				if k < len(text) && text[k] == ')' {
					if n, e := strconv.ParseFloat(strings.TrimSpace(string(text[i+1:k])), 64); e == nil {
						if math.Abs(n) > 20 {
							return nil, errors.New("提示词权重应在 -20 到 20 之间")
						}
						apply(n)
						i = k
						continue
					}
				}
			}
		case 'B':
			if i+5 <= len(text) && string(text[i:i+5]) == "BREAK" && (i == 0 || unicode.IsSpace(text[i-1])) &&
				(i+5 == len(text) || unicode.IsSpace(text[i+5])) {
				flush()
				pieces = append(pieces, promptFragment{Break: true})
				i += 4
				continue
			}
		}
		run.WriteRune(ch)
	}
	flush()
	for len(scopes) > 0 {
		if scopes[len(scopes)-1].left == '(' {
			apply(1.1)
		} else {
			apply(1 / 1.1)
		}
	}
	for _, part := range pieces {
		if math.Abs(part.Weight) > 20 {
			return nil, errors.New("叠加权重过大")
		}
	}
	return pieces, nil
}

var textToken = regexp.MustCompile(`^<[\p{L}\p{N}._-]{1,60}>$`)

func embeddingFile(file string) bool {
	if !filepath.IsAbs(file) || !strings.EqualFold(filepath.Ext(file), ".safetensors") {
		return false
	}
	st, e := os.Stat(file)
	if e != nil || !st.Mode().IsRegular() || st.Size() < 16 || st.Size() > 32<<20 {
		return false
	}
	f, e := os.Open(file)
	if e != nil {
		return false
	}
	defer f.Close()
	var length uint64
	if binary.Read(f, binary.LittleEndian, &length) != nil || length > 64<<10 || int64(length) > st.Size()-8 {
		return false
	}
	var tensors map[string]json.RawMessage
	if json.NewDecoder(io.LimitReader(f, int64(length))).Decode(&tensors) != nil {
		return false
	}
	delete(tensors, "__metadata__")
	if len(tensors) == 0 || len(tensors) > 2 {
		return false
	}
	for _, raw := range tensors {
		var t struct {
			Shape []int  `json:"shape"`
			Type  string `json:"dtype"`
		}
		if json.Unmarshal(raw, &t) != nil || !slices.Contains([]string{"F32", "F16", "BF16"}, t.Type) ||
			len(t.Shape) < 1 ||
			len(t.Shape) > 2 ||
			len(t.Shape) == 2 && (t.Shape[0] < 1 || t.Shape[0] > 256) {
			return false
		}
		n := t.Shape[len(t.Shape)-1]
		if n < 8 || n > 8192 {
			return false
		}
	}
	return true
}
func (s *Service) mediaEmbeddings() M {
	items := []M{}
	if s.member == nil {
		for _, w := range s.inventory() {
			if w.partial || w.format == "diffusers" {
				continue
			}
			for _, p := range w.parts {
				if !embeddingFile(p) {
					continue
				}
				name := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
				items = append(items, M{"id": p, "display_name": name})
			}
		}
	}
	return M{"embeddings": items}
}

func (s *Service) visualPrompt(m, cfg M, f mediaFamily) error {
	vectors := list(m["embeddings"])
	if len(vectors) > 0 {
		if s.member != nil || !slices.Contains([]string{"sd15", "sdxl"}, f.name) || len(vectors) > 8 {
			return errors.New("文本嵌入需要本机 SD 1.5 或 SDXL 管线，最多加载八个")
		}
		entries := []M{}
		used := map[string]bool{}
		for _, item := range vectors {
			p, token := str(obj(item), "id"), str(obj(item), "token")
			if !textToken.MatchString(token) || used[token] || !embeddingFile(p) {
				return errors.New("请选择有效的嵌入文件并设置唯一的 <触发词>")
			}
			used[token] = true
			entries = append(entries, M{"id": p, "token": token})
		}
		cfg["embeddings"] = entries
	}
	if f.name != "sdxl" && f.name != "sd15" || m["prompt_weighting"] == false {
		return nil
	}
	for _, key := range []string{"prompt", "negative_prompt"} {
		src := str(m, key)
		if !utf8.ValidString(src) {
			return errors.New("提示词编码无效")
		}
		parts, e := parseVisualPrompt(src)
		if e != nil {
			return e
		}
		if len(parts) > 0 {
			cfg[key+"_parts"] = parts
		}
	}
	return nil
}
