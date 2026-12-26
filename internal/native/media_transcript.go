package native

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func (s *Service) transcribeMedia(w http.ResponseWriter, r *http.Request, raw bool, m M) (any, error) {
	if r.Method != "POST" {
		return nil, errMediaRoute
	}
	var wave mediaWave
	var source M
	if raw {
		q := r.URL.Query()
		m = M{"model": q.Get("model"), "engine": q.Get("engine"), "title": q.Get("title"), "language": q.Get("language")}
	}
	ctx, done, err := s.mediaTask(r.Context(), "", str(m, "provider_id"))
	if err != nil {
		return nil, err
	}
	defer done()
	if raw {
		b, err := mediaRead(r.Body, mediaSoundMax)
		if err != nil {
			return nil, err
		}
		wave, err = decodeMediaSound(ctx, b)
		if err != nil {
			return nil, err
		}
	} else {
		wave, source, err = s.soundSource(obj(m["source"]))
		if err != nil {
			return nil, err
		}
	}
	stream := !raw && strings.Contains(r.Header.Get("Accept"), "application/x-ndjson")
	event := func(v M) error {
		if err := json.NewEncoder(w).Encode(v); err != nil {
			return err
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return nil
	}
	if stream {
		w.Header().Set("Content-Type", "application/x-ndjson")
		if event(M{"type": "progress", "phase": "transcribing", "duration": wave.duration()}) != nil {
			return nil, sent
		}
	}
	result, err := s.recognize(ctx, wave, m)
	var record M
	if err == nil && strings.TrimSpace(str(result, "text")) != "" && !raw {
		title := str(m, "title")
		if title == "" {
			title = str(source, "name")
		}
		result["title"] = mediaName(title, "录音")
		result["source"] = source
		record, err = s.saveMedia(ctx, "transcript", result, nil)
	}
	if stream {
		if err != nil {
			event(M{"type": "error", "message": err.Error()})
		} else {
			event(M{"type": "complete", "record": record, "text": result["text"], "duration": wave.duration(), "processed_seconds": wave.duration()})
		}
		return nil, sent
	}
	if record != nil {
		result = record
	}
	return result, err
}

func (s *Service) recognize(ctx context.Context, wave mediaWave, m M) (M, error) {
	id := str(m, "model")
	if id == "" {
		return nil, errors.New("请选择转写模型")
	}
	lang := strings.TrimSpace(str(m, "language"))
	if len(lang) > 64 {
		return nil, errors.New("语言标识过长")
	}
	var reply M
	var err error
	if provider := str(m, "provider_id"); provider != "" {
		c, e := s.mediaProvider(provider, id)
		if e != nil {
			return nil, e
		}
		fields := M{"model": id}
		switch {
		case m["speakers"] == true:
			fields["response_format"] = "diarized_json"
			fields["chunking_strategy"] = "auto"
		case m["timestamps"] == true:
			fields["response_format"] = "verbose_json"
		default:
			fields["response_format"] = "json"
		}
		if lang != "" {
			fields["language"] = lang
		}
		if accent := str(m, "speaker_accent"); accent != "" {
			fields["prompt"] = accent
		}
		res, e := c.mediaForm(ctx, "/audio/transcriptions", fields, mediaUpload{"file", "audio.wav", "audio/wav", wave.bytes()})
		if e != nil {
			return nil, e
		}
		reply, err = c.mediaJSONResponse(res, mediaJSONMax)
	} else {
		selected := s.selectedMedia("stt")
		if selected.id != id || str(m, "engine") != "" && str(m, "engine") != "gguf" {
			return nil, errors.New("请先在多媒体中选用对应的 whisper.cpp 模型")
		}
		if m["speakers"] == true {
			return nil, errors.New("说话人区分需要支持分离说话人的语音服务")
		}
		reply, err = selected.whisper(ctx, wave, lang, str(m, "speaker_accent"))
	}
	if err != nil {
		return nil, err
	}
	text, ok := reply["text"].(string)
	if !ok {
		return nil, badReply
	}
	if detected := str(reply, "language"); detected != "" {
		lang = detected
	}
	result := M{"text": strings.TrimSpace(text), "model": id, "duration": wave.duration(), "language": lang}
	if m["timestamps"] == true || m["speakers"] == true {
		spans, speakers := []M{}, []M{}
		seen := map[string]bool{}
		for _, row := range list(reply["segments"]) {
			seg := obj(row)
			start, end := mediaFloat(seg, "start", -1), mediaFloat(seg, "end", -1)
			if start < 0 || end < start || len(spans) >= 20000 {
				continue
			}
			span := M{"start": start, "end": end, "text": str(seg, "text")}
			id := str(seg, "speaker")
			if id != "" && len(id) <= 64 && m["speakers"] == true && id != "__proto__" && id != "constructor" && id != "prototype" {
				if !seen[id] && len(seen) < 64 {
					speakers = append(speakers, M{"id": id, "label": fmt.Sprintf("说话人 %d", len(seen)+1)})
					seen[id] = true
				}
				if seen[id] {
					span["speaker"] = id
				}
			}
			spans = append(spans, span)
		}
		if len(spans) > 0 {
			result["segments"], result["timestamps"] = spans, true
		}
		if len(speakers) > 0 {
			result["speakers"] = speakers
		}
	}
	return result, nil
}

func (selected mediaModel) whisper(ctx context.Context, wave mediaWave, language, accent string) (M, error) {
	if language == "" {
		language = "auto"
	}
	if err := checkMediaWeight(selected.path, true); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "bq-whisper-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if wave.duration() > float64(mediaSoundMax)/(16000*2) {
		return nil, errors.New("录音过长，请分段转写")
	}
	input, err := mediaTemp(dir, "input.wav", bytes.NewReader(wave.mono(16000, mediaSoundMax/2).bytes()), mediaSoundMax)
	if err != nil {
		return nil, err
	}
	output := filepath.Join(dir, "transcript")
	args := []string{"-m", selected.path, "-f", input, "-l", language, "-oj", "-of", output}
	if accent != "" {
		args = append(args, "--prompt", accent)
	}
	_, err = mediaExec(ctx, dir, selected.exe, nil, append(args, selected.args...)...)
	if err != nil {
		return nil, err
	}
	data, err := readMediaOutput(output+".json", mediaJSONMax)
	if err != nil {
		return nil, err
	}
	var raw M
	if json.Unmarshal(data, &raw) != nil || list(raw["transcription"]) == nil {
		return nil, badReply
	}
	var text strings.Builder
	spans := []any{}
	for _, row := range list(raw["transcription"]) {
		part := obj(row)
		t := str(part, "text")
		text.WriteString(t)
		offsets := obj(part["offsets"])
		if offsets["from"] != nil && offsets["to"] != nil {
			spans = append(spans, M{"start": mediaFloat(offsets, "from", 0) / 1000, "end": mediaFloat(offsets, "to", 0) / 1000, "text": t})
		}
	}
	return M{"language": str(obj(raw["result"]), "language"), "text": text.String(), "segments": spans}, nil
}
