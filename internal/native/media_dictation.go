package native

import (
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const dictationDDL = `
CREATE TABLE IF NOT EXISTS bq_dictation(
 id TEXT PRIMARY KEY, text TEXT NOT NULL, engine TEXT NOT NULL, created INTEGER NOT NULL,
 thread TEXT REFERENCES chat_threads(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS bq_dictation_time ON bq_dictation(created DESC,id);`

var invalidVoice = errors.New("无效的语音设置，请检查引擎、词汇、语言和语速")

func voicePreferences(raw M) (M, error) {
	out := M{}
	for k, v := range raw {
		switch k {
		case "button", "automatic", "remember", "dictate":
			if _, ok := v.(bool); !ok {
				return nil, invalidVoice
			}
		case "rate", "pitch", "volume":
			ranges := map[string][2]float64{"rate": {.25, 4}, "pitch": {0, 2}, "volume": {0, 1}}
			bounds := ranges[k]
			if v == nil || visualRange(raw, k, bounds[0], bounds[1], false) != nil {
				return nil, invalidVoice
			}
		case "engine", "recognizer":
			allowed := []string{"system", "local", "custom"}
			if k == "recognizer" {
				allowed = []string{"browser", "local", "custom"}
			}
			if !slices.Contains(allowed, str(raw, k)) {
				return nil, invalidVoice
			}
		case "dictionary":
			values, ok := v.([]any)
			if !ok || len(values) > 256 {
				return nil, invalidVoice
			}
			clean := []M{}
			seen := map[string]bool{}
			for _, item := range values {
				before := strings.TrimSpace(str(obj(item), "heard"))
				after := strings.TrimSpace(str(obj(item), "written"))
				if before == "" {
					before = after
				}
				if after == "" || len(before) > 192 || len(after) > 192 ||
					strings.ContainsAny(before+after, "\n\r\x00") ||
					seen[strings.ToLower(before)] {
					return nil, invalidVoice
				}
				seen[strings.ToLower(before)] = true
				clean = append(clean, M{"heard": before, "written": after})
			}
			out[k] = clean
			continue
		case "systemVoiceURI",
			"providerId",
			"providerVoice",
			"providerModel",
			"providerInstructions",
			"localModel",
			"localModelVariant",
			"localVoiceId",
			"language",
			"sttProvider",
			"sttModel":
			text, ok := v.(string)
			if !ok || len(text) > 2048 || k == "language" && len(text) > 64 || strings.ContainsRune(text, 0) {
				return nil, invalidVoice
			}
			out[k] = strings.TrimSpace(text)
			continue
		default:
			return nil, invalidVoice
		}
		out[k] = v
	}
	if out["engine"] == "custom" && (str(out, "providerId") == "" || str(out, "providerModel") == "") {
		return nil, errors.New("请先选择朗读提供商和模型")
	}
	if out["recognizer"] == "custom" && (str(out, "sttProvider") == "" || str(out, "sttModel") == "") {
		return nil, errors.New("请先选择听写提供商和模型")
	}
	return out, nil
}

func wordRune(r rune) bool {
	return r == '_' || unicode.IsNumber(r) || unicode.Is(unicode.Latin, r)
}

// Match whole Latin words and substrings in scripts without spaces. Match
// longer terms first, treating all user entries as literal strings.
func dictionaryText(text string, items []any) string {
	if len(items) == 0 {
		return text
	}
	entries := map[string]string{}
	terms := []string{}
	for _, item := range items {
		raw := str(obj(item), "heard")
		if raw == "" {
			continue
		}
		entries[strings.ToLower(raw)] = str(obj(item), "written")
		terms = append(terms, regexp.QuoteMeta(raw))
	}
	if len(terms) == 0 {
		return text
	}
	slices.SortStableFunc(terms, func(a, b string) int { return len(b) - len(a) })
	pattern, e := regexp.Compile("(?i:" + strings.Join(terms, "|") + ")")
	if e != nil {
		return text
	}
	var result strings.Builder
	offset := 0
	for _, pair := range pattern.FindAllStringIndex(text, -1) {
		start, end := pair[0], pair[1]
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		first, _ := utf8.DecodeRuneInString(text[start:end])
		last, _ := utf8.DecodeLastRuneInString(text[start:end])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if wordRune(before) && wordRune(first) || wordRune(last) && wordRune(after) {
			continue
		}
		value := entries[strings.ToLower(text[start:end])]
		if value == "" {
			continue
		}
		result.WriteString(text[offset:start])
		result.WriteString(value)
		offset = end
		if result.Len() > 256<<10 {
			return text
		}
	}
	result.WriteString(text[offset:])
	return result.String()
}

func (s *Service) dictation(r *http.Request, path string, m M) (M, error) {
	if !s.owner() {
		return nil, noAccess
	}
	const key = "voice_preferences"
	if path == "preferences" {
		if r.Method == "GET" {
			return obj(s.get(key, M{})), nil
		}
		if r.Method != "PUT" {
			return nil, errMediaRoute
		}
		data, e := voicePreferences(m)
		if e != nil {
			return nil, e
		}
		if e = s.set(key, data); e != nil {
			return nil, e
		}
		return data, nil
	}
	if r.Method == "GET" {
		query := r.URL.Query()
		filter := strings.TrimSpace(query.Get("q"))
		start, _ := strconv.Atoi(query.Get("offset"))
		order := map[string]string{"oldest": "created ASC", "alpha": "text COLLATE NOCASE ASC", "newest": "created DESC"}[query.Get("order")]
		if order == "" {
			order = "created DESC"
		}
		data, e := rows(
			s.db,
			`SELECT d.id,d.text,d.engine,d.created,d.thread,t.title FROM bq_dictation d LEFT JOIN chat_threads t ON t.id=d.thread WHERE instr(lower(d.text),lower(?))>0 ORDER BY d.`+order+`,d.id LIMIT 31 OFFSET ?`,
			filter,
			max(0, start),
		)
		return M{"items": data[:min(len(data), 30)], "more": len(data) > 30}, e
	}
	if r.Method != "POST" {
		return nil, errMediaRoute
	}
	switch str(m, "action") {
	case "format":
		raw := strings.TrimSpace(str(m, "text"))
		if raw == "" || len(raw) > 256<<10 {
			return nil, errors.New("听写文本为空或超过 256 KiB")
		}
		settings := obj(s.get(key, M{}))
		value := dictionaryText(raw, list(settings["dictionary"]))
		out := M{"text": value}
		if settings["remember"] != true || m["temporary"] == true || m["save"] != true {
			return out, nil
		}
		id := randomID()
		engine := str(m, "engine")
		if !slices.Contains([]string{"custom", "local", "browser"}, engine) {
			return nil, invalidVoice
		}
		_, e := s.db.Exec(
			"INSERT INTO bq_dictation(id,text,engine,created,thread) VALUES(?,?,?,?, (SELECT id FROM chat_threads WHERE id=?))",
			id,
			value,
			engine,
			now(),
			str(m, "thread"),
		)
		if e == nil {
			out["id"] = id
		}
		return out, e
	case "clear":
		if m["confirmed"] != true {
			return nil, noAccess
		}
		_, e := s.db.Exec("DELETE FROM bq_dictation")
		return M{"cleared": true}, e
	case "delete":
		if m["confirmed"] != true {
			return nil, noAccess
		}
		id := str(m, "id")
		tx, e := s.db.BeginTx(r.Context(), nil)
		if e != nil {
			return nil, e
		}
		defer tx.Rollback()
		var thread sql.NullString
		if e = tx.QueryRow("SELECT thread FROM bq_dictation WHERE id=?", id).Scan(&thread); e != nil {
			return nil, errMediaMissing
		}
		if _, e = tx.Exec("DELETE FROM bq_dictation WHERE id=?", id); e != nil {
			return nil, e
		}
		if m["delete_thread"] == true {
			if !thread.Valid || str(m, "thread") != thread.String {
				return nil, errors.New("关联对话已变更，请刷新")
			}
			if _, e = tx.Exec("DELETE FROM chat_threads WHERE id=?", thread.String); e != nil {
				return nil, e
			}
		}
		if e = tx.Commit(); e != nil {
			return nil, e
		}
		if m["delete_thread"] == true {
			s.revoke("threads/" + thread.String)
		}
		return M{"deleted": true}, nil
	}
	return nil, errMediaRoute
}

func (s *Service) dictateWithProvider(r *http.Request, m M) (M, error) {
	provider := str(m, "provider_id")
	if provider == "" || str(m, "model") == "" || m["share"] != true || m["version"] == nil || !s.owner() {
		return nil, noAccess
	}
	data, e := mediaBase64(str(m, "audio"), 32<<20)
	if e != nil {
		return nil, e
	}
	ctx, end, e := s.mediaTask(r.Context(), "", provider)
	if e != nil {
		return nil, e
	}
	defer end()
	wave, e := decodeMediaSound(ctx, data)
	if e != nil {
		return nil, e
	}
	return s.recognize(
		ctx,
		wave,
		M{
			"dictate":     true,
			"model":       m["model"],
			"provider_id": provider,
			"version":     m["version"],
			"language":    m["language"],
		},
		nil,
	)
}
