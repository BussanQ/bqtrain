package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/abadojack/whatlanggo"
)

// Structural markers are never entrusted to the model. Only caption bodies
// are translated, then patched back into the original time-coded document.
var timestampLine = regexp.MustCompile(
	`^\s*(?:[0-9]{1,3}:)?[0-9]{2}:[0-9]{2}[.,][0-9]{3}\s+-->\s+(?:[0-9]{1,3}:)?[0-9]{2}:[0-9]{2}[.,][0-9]{3}(?:\s+.*)?$`,
)

type translateSegment struct{ prefix, text string }
type translationPlan struct {
	parts     []translateSegment
	tail      string
	kind      string
	lineBreak string
}

func detectedLanguage(text string) M {
	sample := excerpt(text, 8000)
	info := whatlanggo.Detect(sample)
	name := info.Lang.Iso6391()
	han, kana, hangul := 0, 0, 0
	for _, r := range sample {
		switch {
		case unicode.Is(unicode.Han, r):
			han++
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			kana++
		case unicode.Is(unicode.Hangul, r):
			hangul++
		}
	}
	reliable := info.IsReliable()
	switch {
	case kana > 0 && kana*5 >= han:
		name, reliable = "ja", true
	case hangul > 1:
		name, reliable = "ko", true
	case (name == "zh" || han > 0 && han*3 > utf8.RuneCountInString(sample)) && kana == 0:
		name, reliable = "zh-CN", true
	case name == "no":
		name = "nb"
	}
	return M{"language": name, "reliable": reliable, "confidence": info.Confidence}
}
func planTranslation(text, kind string, limit int) (translationPlan, error) {
	plan := translationPlan{kind: kind, lineBreak: "\n"}
	if len(text) > 2<<20 || strings.TrimSpace(text) == "" || strings.IndexByte(text, 0) != -1 {
		return plan, errors.New("请提供 2 MiB 以内的待译内容")
	}
	if strings.Contains(text, "\r\n") {
		plan.lineBreak = "\r\n"
	}
	raw := strings.ReplaceAll(text, "\r\n", "\n")
	switch kind {
	case "srt", "vtt", "image":
		lines := strings.Split(raw, "\n")
		start := 0
		for i, line := range lines {
			if kind != "image" {
				if !timestampLine.MatchString(line) {
					continue
				}
				i++
			}
			if i >= len(lines) || i < start || strings.TrimSpace(lines[i]) == "" {
				continue
			}
			last := i + 1
			if kind != "image" {
				for last < len(lines) && strings.TrimSpace(lines[last]) != "" && !timestampLine.MatchString(lines[last]) {
					last++
				}
			}
			header := strings.Join(lines[start:i], "\n")
			if i > start || start != 0 {
				header += "\n"
			}
			if start > 0 && i > start {
				header = "\n" + header
			}
			plan.parts = append(plan.parts, translateSegment{header, strings.Join(lines[i:last], "\n")})
			start = last
		}
		if start < len(lines) {
			plan.tail = "\n" + strings.Join(lines[start:], "\n")
		}
	case "text", "":
		plan.kind = "text"
		remaining := []rune(raw)
		prefix := ""
		for len(remaining) > 0 {
			stop := min(limit, len(remaining))
			if stop < len(remaining) {
				for i := stop - 1; i >= limit/2; i-- {
					if remaining[i] == '\n' {
						stop = i + 1
						break
					}
					if stop == limit && strings.ContainsRune("。！？.?! ", remaining[i]) {
						stop = i + 1
					}
				}
			}
			current := string(remaining[:stop])
			remaining = remaining[stop:]
			trim := strings.TrimSpace(current)
			if trim == "" {
				prefix += current
				continue
			}
			left := strings.Index(current, trim)
			plan.parts = append(plan.parts, translateSegment{prefix + current[:left], trim})
			prefix = current[left+len(trim):]
		}
		plan.tail = prefix
	default:
		return plan, errors.New("未知翻译格式")
	}
	if len(plan.parts) == 0 || len(plan.parts) > 2048 {
		return plan, errors.New("没有可翻译的段落或超过 2048 段")
	}
	return plan, nil
}

func (p translationPlan) content(index int, text string) (string, error) {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" || strings.ContainsRune(text, 0) {
		return "", errors.New("模型没有返回译文")
	}
	if p.kind == "image" {
		text = strings.Join(strings.Fields(text), " ")
	}
	if (p.kind == "srt" || p.kind == "vtt") &&
		(strings.Contains(text, "-->") || strings.Contains(text, "\r") || strings.Contains(text, "\n\n")) {
		return "", errors.New("字幕译文包含时间码或空段，请检查模型或提示词")
	}
	return p.parts[index].prefix + text, nil
}
func translationArray(reply string, n int) ([]string, error) {
	if n == 1 {
		return []string{reply}, nil
	}
	var values []string
	first, last := strings.IndexByte(reply, '['), strings.LastIndexByte(reply, ']')
	if first < 0 || last <= first || json.Unmarshal([]byte(reply[first:last+1]), &values) != nil || len(values) != n {
		return nil, errors.New("模型返回的段数不匹配。请启用逐条翻译后重试")
	}
	return values, nil
}

func (s *Service) translationHTTP(w http.ResponseWriter, r *http.Request, path string, m M) (any, error) {
	if r.Method != "POST" {
		return nil, pass
	}
	text := str(m, "text")
	if path == "chat/detect-language" {
		return detectedLanguage(text), nil
	}
	prompt := strings.TrimSpace(str(m, "prompt"))
	if prompt == "" || len(prompt) > 16<<10 {
		return nil, errors.New("请提供翻译要求，最多 16 KiB")
	}
	temperature, ok := m["temperature"].(float64)
	if !ok {
		temperature = .2
	}
	topP, ok := m["top_p"].(float64)
	if !ok {
		topP = .95
	}
	budget := num(m, "max_tokens")
	if budget < 1 || budget > 131072 || temperature < 0 || temperature > 2 || topP <= 0 || topP > 1 {
		return nil, errors.New("请检查翻译采样设置")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Minute)
	defer cancel()
	srv, release, e := s.textModel(ctx, m, cancel)
	if e != nil {
		return nil, e
	}
	defer release()
	if srv.ctx > 0 {
		budget = min(budget, max(64, srv.ctx/2))
	}
	plan, e := planTranslation(text, str(m, "format"), max(128, min(3200, budget*2/3)))
	if e != nil {
		return nil, e
	}
	batch := 1
	if plan.kind != "text" && m["separate"] != true {
		batch = 12
	}
	w.Header().Set("Content-Type", "text/event-stream")
	ctl := http.NewResponseController(w)
	emit := func(v M) error {
		if _, e := fmt.Fprintf(w, "data: %s\n\n", encode(v)); e != nil {
			return e
		}
		return ctl.Flush()
	}
	total := len(plan.parts)
	send := func(out string) error {
		if plan.lineBreak != "\n" {
			out = strings.ReplaceAll(out, "\n", plan.lineBreak)
		}
		return emit(M{"text": out})
	}
	run := func() error {
		for index := 0; index < total; {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			hi := index
			chunk := []string{}
			length := 0
			for hi < min(index+batch, total) {
				src := plan.parts[hi].text
				length += utf8.RuneCountInString(src)
				if hi > index && length > max(64, budget*2/3) {
					break
				}
				chunk = append(chunk, src)
				hi++
			}
			system, input := prompt, chunk[0]
			if len(chunk) > 1 {
				system += "\n输入是原文字符串组成的 JSON 数组。逐条翻译，仅返回长度与顺序完全一致的 JSON 字符串数组，不合并、不拆分、不加说明或代码块。"
				input = encode(chunk)
			}
			if e := emit(M{"part": index + 1, "through": hi, "total": total}); e != nil {
				return e
			}
			streaming := plan.kind == "text"
			req := M{
				"model":           srv.id,
				"stream":          streaming,
				"max_tokens":      budget,
				"temperature":     temperature,
				"top_p":           topP,
				"enable_thinking": false,
				"messages":        []any{M{"role": "system", "content": system}, M{"role": "user", "content": input}},
			}
			if streaming {
				if e := send(plan.parts[index].prefix); e != nil {
					return e
				}
			}
			response, e := s.complete(ctx, srv, req)
			if e != nil {
				return e
			}
			if streaming {
				if e = streamTranslation(response, send); e != nil {
					return e
				}
			} else {
				body, e := readDataModelResponse(response)
				if e != nil {
					return e
				}
				choices := list(body["choices"])
				if len(choices) == 0 {
					return badReply
				}
				choice := obj(choices[0])
				if choice["finish_reason"] == "length" {
					return translationLimit
				}
				translated, e := translationArray(str(obj(choice["message"]), "content"), len(chunk))
				if e != nil {
					return e
				}
				var out strings.Builder
				for offset, value := range translated {
					content, e := plan.content(index+offset, value)
					if e != nil {
						return e
					}
					out.WriteString(content)
				}
				if e = send(out.String()); e != nil {
					return e
				}
			}
			index = hi
		}
		return send(plan.tail)
	}
	if e = run(); e != nil {
		_ = emit(M{"error": e.Error(), "clipped": errors.Is(e, translationLimit)})
	} else {
		_ = emit(M{"complete": true})
	}
	return nil, sent
}

var translationLimit = errors.New("输出达到上限，已保留已完成的部分，请提高输出长度")

func streamTranslation(response *http.Response, emit func(string) error) error {
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("翻译服务 HTTP %d", response.StatusCode)
	}
	scan := bufio.NewScanner(io.LimitReader(response.Body, 32<<20))
	scan.Buffer(make([]byte, 4096), 4<<20)
	received := false
	for scan.Scan() {
		data, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" && received {
			return nil
		}
		var event M
		if json.Unmarshal([]byte(data), &event) != nil || event["error"] != nil {
			return badReply
		}
		if choices := list(event["choices"]); len(choices) > 0 {
			choice := obj(choices[0])
			if text := str(obj(choice["delta"]), "content"); text != "" {
				received = true
				if e := emit(text); e != nil {
					return e
				}
			}
			switch choice["finish_reason"] {
			case "length":
				return translationLimit
			case "content_filter":
				return errors.New("译文被模型服务过滤")
			}
		}
	}
	return errors.New("翻译连接中断，输出可能不完整")
}
