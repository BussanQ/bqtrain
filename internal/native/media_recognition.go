package native

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func (s *Service) computeSpeech(
	ctx context.Context,
	model mediaModel,
	source mediaWave,
	lang string,
	options M,
	event func(M) error,
) (M, error) {
	if source.duration() > float64(mediaSoundMax)/(16000*2) {
		return nil, errors.New("录音过长，请分段转写")
	}
	dir, e := os.MkdirTemp(s.root, ".voice-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(dir)
	wave := source.mono(16000, mediaSoundMax/2)
	if model.family == "transformers" {
		input, e := mediaTemp(dir, "input.wav", bytes.NewReader(wave.bytes()), mediaSoundMax)
		if e != nil {
			return nil, e
		}
		cfg := M{
			"input":      input,
			"folder":     model.path,
			"language":   lang,
			"timestamps": options["timestamps"] == true || options["speakers"] == true,
			"device":     model.memory,
			"accent":     str(options, "speaker_accent"),
			"translate":  options["translate"] == true,
		}
		if turns, ok := options["_turns"].([]speechTurn); ok {
			cfg["turns"] = turns
		}
		return s.runWorker(ctx, "transcribe", cfg, nil, func(info M) error {
			if event == nil || info["event"] != "progress" {
				return nil
			}
			return event(
				M{
					"type":              "progress",
					"phase":             info["phase"],
					"text":              info["text"],
					"duration":          info["duration"],
					"processed_seconds": info["processed_seconds"],
				},
			)
		})
	}
	if !pathExists(model.exe) || checkMediaWeight(model.path, false) != nil {
		return nil, errors.New("转写引擎或权重已变化，请重新选用")
	}
	maxSec := 26
	if options["timestamps"] == true || options["speakers"] == true {
		maxSec = 10
	}
	seconds := wave.duration()
	segments := []any{}
	var transcript strings.Builder
	detected := lang
	coarse := false
	for start := 0; start < len(wave.pcm); {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		end := voiceBoundary(wave.pcm, start, maxSec)
		lo, hi := float64(start)/32000, float64(end)/32000
		chunk := mediaWave{rate: 16000, channels: 1, pcm: wave.pcm[start:end]}
		input, e := mediaTemp(dir, "input.wav", bytes.NewReader(chunk.bytes()), mediaSoundMax)
		if e != nil {
			return nil, e
		}
		var text string
		var spans []any
		switch model.family {
		case "mtmd":
			if checkMediaWeight(str(model.tuning, "projector"), false) != nil {
				return nil, errors.New("音频投影文件不可用")
			}
			prompt := "Transcribe this recording faithfully."
			if lang != "" && lang != "auto" {
				prompt += " Language: " + lang + "."
			}
			if hint := str(options, "speaker_accent"); hint != "" {
				prompt += " Vocabulary: " + hint
			}
			args := []string{
				"-m",
				model.path,
				"--mmproj",
				str(model.tuning, "projector"),
				"--audio",
				input,
				"--ctx-size",
				strconv.Itoa(num(model.tuning, "context")),
				"-n",
				"1024",
				"--temp",
				"0",
				"-p",
				prompt,
			}
			if model.memory == "cpu" {
				args = append(args, "-ngl", "0", "--no-mmproj-offload")
			}
			out := &mediaBuffer{limit: mediaJSONMax}
			if e = runMediaExecutable(ctx, dir, "llama-mtmd-cli", model.exe, nil, out, args...); e != nil {
				return nil, e
			}
			value := strings.TrimSpace(out.buf.String())
			head, body, found := strings.Cut(value, "<asr_text>")
			if found {
				if language, ok := strings.CutPrefix(head, "language "); ok && len(language) <= 64 {
					detected = strings.TrimSpace(language)
				}
				text = strings.TrimSpace(body)
			} else {
				text = value
			}
			text = strings.TrimSuffix(text, "<|im_end|>")
		case "audiocpp":
			text, spans, e = model.audioCppChunk(ctx, dir, input, lang)
			if e != nil {
				return nil, e
			}
		default:
			return nil, noAccess
		}
		_ = os.Remove(input)
		if text != "" {
			if transcript.Len() != 0 {
				transcript.WriteString(" ")
			}
			transcript.WriteString(text)
			if len(spans) == 0 {
				coarse = true
				segments = append(segments, M{"start": lo, "end": hi, "text": text})
			} else {
				for _, v := range spans {
					part := obj(v)
					begin, finish := mediaFloat(part, "start", 0), mediaFloat(part, "end", hi-lo)
					if begin >= 0 && finish > begin && lo+begin < hi {
						segments = append(segments, M{"start": lo + begin, "end": min(hi, lo+finish), "text": str(part, "text")})
					}
				}
			}
		}
		if transcript.Len() > mediaJSONMax/2 || len(segments) > 20000 {
			return nil, errMediaSize
		}
		if event != nil {
			if e = event(M{"type": "progress", "phase": "transcribing", "duration": seconds, "processed_seconds": hi, "text": transcript.String()}); e != nil {
				return nil, e
			}
		}
		start = end
	}
	return M{"text": transcript.String(), "language": detected, "segments": segments, "approximate": coarse}, nil
}

// The last three seconds of a window are searched for a low-energy boundary.
// Work in sample pairs so a new window never starts between PCM bytes.
func voiceBoundary(data []byte, start, seconds int) int {
	end := start + 32000*seconds
	if end >= len(data) {
		return len(data)
	}
	step := 1600
	point, best := end, int64(1<<62)
	for p := end - step; p >= end-3*32000; p -= step {
		sum := int64(0)
		for i := p; i < p+step; i += 2 {
			value := int64(int16(binary.LittleEndian.Uint16(data[i : i+2])))
			sum += value * value
		}
		if sum < best {
			best = sum
			point = p + step/2
		}
	}
	return point
}

func (model mediaModel) audioCppChunk(ctx context.Context, dir, input, lang string) (string, []any, error) {
	backend := "best"
	if model.memory == "cpu" {
		backend = "cpu"
	}
	family := str(model.tuning, "family")
	file, spans := join(dir, "text.txt"), join(dir, "times.json")
	defer os.Remove(file)
	defer os.Remove(spans)
	args := []string{
		"--task",
		"asr",
		"--family",
		family,
		"--model",
		model.path,
		"--backend",
		backend,
		"--mode",
		"offline",
		"--audio",
		input,
		"--text-out",
		file,
		"--segments-out",
		spans,
	}
	if lang != "" && lang != "auto" && family != "moonshine_asr" {
		args = append(args, "--language", lang)
	}
	output := &mediaBuffer{limit: mediaJSONMax}
	if e := runMediaExecutable(ctx, dir, "audio.cpp", model.exe, nil, output, args...); e != nil {
		return "", nil, e
	}
	raw, e := readMediaOutput(file, mediaJSONMax)
	if e != nil {
		if info, err := os.Stat(file); err == nil && info.Size() == 0 {
			return "", nil, nil
		}
		if _, value, ok := strings.Cut(output.buf.String(), "text_output="); ok {
			text, _, _ := strings.Cut(value, "\n")
			return strings.TrimSpace(text), nil, nil
		}
		return "", nil, fmt.Errorf("未收到 %s 转写结果", family)
	}
	var timed []any
	if data, e := readMediaOutput(spans, mediaJSONMax); e == nil {
		var result any
		if json.Unmarshal(data, &result) == nil {
			timed = list(result)
			if timed == nil {
				timed = list(obj(result)["segments"])
			}
		}
	}
	return strings.TrimSpace(string(raw)), timed, nil
}
