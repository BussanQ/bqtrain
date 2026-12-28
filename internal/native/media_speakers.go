package native

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"

	"bqtrain/internal/engines"
)

type speechTurn struct {
	Start   int    `json:"start_sample"`
	End     int    `json:"end_sample"`
	Speaker string `json:"speaker_id"`
}

func (s *Service) sortformer() string {
	if !s.sttAllowed("sortformer", "diarization") {
		return ""
	}
	repo, files, _ := speechFiles("sortformer", "diarization", "")
	if len(files) == 0 {
		return ""
	}
	return s.cachedMedia(repo, files[0])
}
func (s *Service) speakerTurns(ctx context.Context, wave mediaWave, device string) ([]speechTurn, error) {
	release, e := s.speechHost().managed.lease(engines.Audio)
	if e != nil {
		return nil, e
	}
	defer release()
	tool := s.audioCLI()
	path := s.sortformer()
	if tool == "" || checkMediaWeight(path, false) != nil {
		return nil, errors.New("请先安装 audio.cpp 并下载 Sortformer 说话人模型")
	}
	if wave.duration() > float64(mediaSoundMax)/32000 {
		return nil, errMediaSize
	}
	dir, e := os.MkdirTemp(s.root, ".speakers-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(dir)
	mono := wave.mono(16000, mediaSoundMax/2)
	in, e := mediaTemp(dir, "speech.wav", bytes.NewReader(mono.bytes()), mediaSoundMax)
	if e != nil {
		return nil, e
	}
	out := join(dir, "segments.json")
	backend := "best"
	if device == "cpu" {
		backend = "cpu"
	}
	if e = runMediaExecutable(ctx, dir, "audio.cpp", tool, nil, io.Discard, "--task", "diar", "--family", "sortformer_diar", "--model", path, "--backend", backend, "--mode", "offline", "--audio", in, "--turns-out", out); e != nil {
		return nil, e
	}
	raw, e := readMediaOutput(out, mediaJSONMax)
	if e != nil {
		return nil, e
	}
	var turns []speechTurn
	if json.Unmarshal(raw, &turns) != nil || len(turns) > 20000 {
		return nil, badReply
	}
	slices.SortStableFunc(turns, func(a, b speechTurn) int { return a.Start - b.Start })
	spans := []speechTurn{}
	for _, v := range turns {
		v.End = min(v.End, len(mono.pcm)/2)
		if v.Start < 0 || v.Start >= v.End || !mediaID.MatchString(v.Speaker) || len(v.Speaker) > 64 {
			continue
		}
		if n := len(spans); n > 0 && spans[n-1].Speaker == v.Speaker && v.Start <= spans[n-1].End+8000 {
			spans[n-1].End = max(spans[n-1].End, v.End)
		} else {
			spans = append(spans, v)
		}
	}
	return spans, nil
}

func (s *Service) recognizeTurns(
	ctx context.Context,
	selected mediaModel,
	source mediaWave,
	lang string,
	m M,
	event func(M) error,
) (M, error) {
	if event != nil {
		if e := event(M{"type": "progress", "phase": "diarizing", "duration": source.duration()}); e != nil {
			return nil, e
		}
	}
	turns, e := s.speakerTurns(ctx, source, selected.memory)
	if e != nil {
		return nil, e
	}
	if len(turns) == 0 {
		return M{"text": ""}, nil
	}
	// Keep the Transformers model loaded for the whole recording. Each CLI
	// invocation receives only the selected turn, in mono 16 kHz PCM.
	if selected.family == "transformers" {
		m["_turns"] = turns
		return s.computeSpeech(ctx, selected, source, lang, m, event)
	}
	mono := source.mono(16000, mediaSoundMax/2)
	parts := []string{}
	segments := []any{}
	language := lang
	approximate := false
	for _, v := range turns {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		cut := mediaWave{rate: 16000, channels: 1, pcm: mono.pcm[v.Start*2 : v.End*2]}
		var data M
		if selected.family == "gguf" {
			data, e = selected.whisper(ctx, cut, lang, str(m, "speaker_accent"))
		} else {
			data, e = s.computeSpeech(ctx, selected, cut, lang, m, nil)
		}
		if e != nil {
			return nil, e
		}
		text := strings.TrimSpace(str(data, "text"))
		if text == "" {
			continue
		}
		if str(data, "language") != "" {
			language = str(data, "language")
		}
		parts = append(parts, text)
		steps := list(data["segments"])
		if len(steps) == 0 {
			steps = []any{M{"start": 0., "end": cut.duration(), "text": text}}
			approximate = true
		}
		if data["approximate"] == true {
			approximate = true
		}
		offset := float64(v.Start) / 16000
		for _, step := range steps {
			row := obj(step)
			segments = append(
				segments,
				M{
					"speaker": v.Speaker,
					"text":    row["text"],
					"start":   offset + max(0, mediaFloat(row, "start", 0)),
					"end":     offset + min(cut.duration(), mediaFloat(row, "end", cut.duration())),
				},
			)
		}
		if event != nil {
			if e = event(M{"type": "progress", "phase": "transcribing", "text": strings.Join(parts, "\n"), "processed_seconds": float64(v.End) / 16000, "duration": source.duration()}); e != nil {
				return nil, e
			}
		}
	}
	return M{
		"text":        strings.Join(parts, "\n"),
		"language":    language,
		"segments":    segments,
		"approximate": approximate,
	}, nil
}
