package native

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestAudioCatalogAssets(t *testing.T) {
	if os.Getenv("BQTRAIN_AUDIO_ASSETS_TEST") != "1" {
		t.Skip("opt in download selected public audio GGUF and run on generated speech")
	}
	s := testVisualService(t)
	raw, err := os.ReadFile(os.Getenv("BQTRAIN_SPEECH_FIXTURE"))
	if err != nil {
		t.Fatal(err)
	}
	clip := mediaResponse(t, s, "POST", audioAPI+"inputs?name=source.wav", raw)
	names := []string{"kokoro-82m", "htdemucs", "pocket-tts-en", "moss-tts-nano"}
	if os.Getenv("BQTRAIN_AUDIO_EXTENDED") == "1" {
		names = append(names, "piper-en-us-lessac", "chatterbox", "dots-tts-edit", "stable-audio-3-small-sfx")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			id := "audiocpp-" + name
			cfg := M{"model_path": id, "device": "cpu"}
			plan := mediaResponse(t, s, "POST", audioAPI+"download-plan", cfg)
			t.Log("weights", num(plan, "required_bytes"), str(plan, "revision"))
			if entries := list(plan["entries"]); len(entries) > 0 {
				items := list(obj(entries[0])["files"])
				if !slices.EqualFunc(items, audioSpec(id).files(""), func(v any, f string) bool { return v == f }) {
					t.Fatal(entries)
				}
				cfg["download"], cfg["download_files"], cfg["hub_source"], cfg["revision"] = true, items, plan["hub_source"], plan["revision"]
				cfg["gguf_variant"] = "invalid"
				mediaCall(t, s, "POST", audioAPI+"load", cfg, 400)
				delete(cfg, "gguf_variant")
			}
			data := mediaResponse(t, s, "POST", audioAPI+"load", cfg)
			if data["model_identifier"] != id || data["family"] != audioSpec(id).family {
				t.Fatal(data)
			}
			if os.Getenv("BQTRAIN_AUDIO_FETCH_ONLY") == "1" {
				return
			}
			msg := M{
				"model":    id,
				"load_id":  data["load_id"],
				"workflow": "speak",
				"text":     "大家好，今天一起测试语音合成。",
				"voice":    "zf_xiaobei",
				"language": "zh",
			}
			n := 1
			switch name {
			case "piper-en-us-lessac":
				msg = M{"model": id, "workflow": "speak", "text": "Testing another offline speech generator."}
			case "chatterbox":
				reference, e := os.ReadFile(os.Getenv("BQTRAIN_SPEECH_REFERENCE"))
				if e != nil {
					t.Fatal(e)
				}
				second := mediaResponse(t, s, "POST", audioAPI+"inputs?name=reference.wav", reference)
				msg = M{
					"model":    id,
					"workflow": "convert",
					"inputs":   M{"source": M{"input_id": clip["id"]}, "target": M{"input_id": second["id"]}},
				}
			case "dots-tts-edit":
				msg = M{
					"model":    id,
					"workflow": "edit",
					"inputs":   M{"source": M{"input_id": clip["id"]}},
					"edit": M{
						"mode":   "words",
						"markup": `Hello world. This is a test of the <sub targ="new">local</sub> speech recognition system.`,
					},
				}
			case "stable-audio-3-small-sfx":
				msg = M{
					"model":      id,
					"workflow":   "music",
					"mode":       "sfx",
					"text":       "Soft rain falling on a tin roof, outdoors, no music, no speech.",
					"duration_s": 4,
					"seed":       42,
					"options":    M{"num_inference_steps": 4},
				}
			case "htdemucs":
				n = 4
				msg = M{"model": id, "workflow": "separate", "inputs": M{"source": M{"input_id": clip["id"]}}}
			case "pocket-tts-en":
				msg = M{
					"model":    id,
					"workflow": "speak",
					"text":     "Hello and welcome to the offline speech synthesis test.",
					"voice":    "alba",
				}
			case "moss-tts-nano":
				msg = M{
					"model":    id,
					"workflow": "clone",
					"text":     "This is a local speech synthesis test.",
					"inputs": M{
						"reference":      M{"input_id": clip["id"]},
						"reference_text": "Hello world. This is a test of the local speech recognition system.",
					},
				}
			}
			result := mediaResponse(t, s, "POST", audioAPI+"run", msg)
			rows := list(result["clips"])
			if len(rows) != n {
				t.Fatal(len(rows))
			}
			for _, row := range rows {
				item := obj(row)
				id := str(item, "id")
				output := mediaCall(t, s, "GET", audioAPI+"gallery/"+id+"/file", nil, 200)
				wave, e := readMediaWave(output.Body.Bytes())
				if e != nil || wave.duration() < 0.2 {
					t.Fatal("missing PCM", e)
				}
				t.Log(item["role"], wave.duration(), wave.analyze()["peak_dbfs"])
				if os.Getenv("BQTRAIN_VERIFY_EDIT") == "1" && name == "dots-tts-edit" {
					mediaResponse(
						t,
						s,
						"POST",
						audioAPI+"stt/load",
						M{"model": "tiny", "engine": "gguf", "device": "cpu"},
					)
					transcript := mediaResponse(
						t,
						s,
						"POST",
						audioAPI+"transcribe/raw?engine=gguf&model=tiny&language=en",
						wave.bytes(),
					)
					text := strings.ToLower(str(transcript, "text"))
					t.Log("edit recognition", text)
					if !strings.Contains(text, "new") || strings.Contains(text, "local") ||
						!strings.Contains(text, "speech") {
						t.Fatal("word substitution not recognized")
					}
				}
			}
			mediaResponse(t, s, "POST", audioAPI+"unload", M{"model_path": id})
			mediaCall(t, s, "POST", audioAPI+"run", msg, 400)
		})
	}
}
func TestAudioPackageCatalog(t *testing.T) {
	seen := map[string]bool{}
	for _, item := range audioPackages {
		if item.label == "" || item.family == "" || seen[item.id()] || !safeFile(item.filename("")) ||
			item.filename("../../") != "" ||
			item.filename("q8_0/foo") != "" {
			t.Fatal(item)
		}
		seen[item.id()] = true
		for _, flow := range strings.Fields(item.flows) {
			if !slices.Contains([]string{"speak", "edit", "clone", "convert", "separate", "music"}, flow) {
				t.Fatal(flow)
			}
		}
	}
}

func TestAudioCLIMatrix(t *testing.T) {
	s := testService(t)
	raw := waveFixture()
	source := M{"input_id": mediaResponse(t, s, "POST", audioAPI+"inputs", raw)["id"]}
	wav, _ := readMediaWave(raw)
	cases := []struct {
		name, flow, task string
		params           M
		want             []string
	}{
		{
			"firered-audio",
			"edit",
			"gen",
			M{"edit": M{"mode": "words", "instructions": []any{"set the speaking rate to 0.9x"}}},
			[]string{"template_name=semantic_edit", "instruct=set the speaking rate to 0.9x"},
		},
		{
			"firered-audio",
			"edit",
			"gen",
			M{"edit": M{"mode": "delivery", "pitch_steps": -3}},
			[]string{"template_name=acoustic_edit", "instruct=shift the pitch by -3 steps"},
		},
		{
			"dots-tts-edit",
			"edit",
			"tts",
			M{"edit": M{"mode": "words", "markup": "<del>one</del> two"}},
			[]string{"template_name=edit", "<del>one</del> two"},
		},
		{"vevo2", "edit", "s2s", M{}, []string{"editing", "--target-text"}},
		{
			"vevo2",
			"convert",
			"vc",
			M{"convert": M{"style": "target"}},
			[]string{"style_converted_vc", "--target-voice", "--style-ref"},
		},
		{
			"seed-vc",
			"convert",
			"svc",
			M{"convert": M{"mode": "singing", "pitch": -2}},
			[]string{"v1_svc", "semitone_shift=-2"},
		},
		{"qwen3-tts-1.7b-customvoice", "speak", "tts", M{"voice": "Ryan"}, []string{"--voice-id", "Ryan"}},
		{"qwen3-tts-1.7b-voicedesign", "speak", "vdes", M{"instructions": "gentle"}, []string{"--instruct", "gentle"}},
		{"qwen3-tts-0.6b-base", "clone", "tts", M{}, []string{"--voice-ref", "--reference-text"}},
		{"kokoro-82m", "speak", "tts", M{"voice": "af_heart(1)+af_bella(0.5)"}, []string{"af_heart(1)+af_bella(0.5)"}},
		{
			"ace-step-1.5-base",
			"music",
			"gen",
			M{"mode": "edit", "edit": M{"action": "extend", "extend_s": 4}},
			[]string{"repaint", "--repaint-end", "5"},
		},
		{
			"stable-audio-3-small-sfx",
			"music",
			"gen",
			M{"mode": "edit", "edit": M{"action": "inpaint", "ranges": []any{M{"start_s": .2, "end_s": .8}}}},
			[]string{"audio_input_kind=inpaint_audio", "inpaint_mask_start_sec=0.2", "inpaint_mask_end_sec=0.8"},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name+"-"+tt.flow, func(t *testing.T) {
			m := tt.params
			m["model"], m["workflow"], m["text"] = "audiocpp-"+tt.name, tt.flow, "spoken words test"
			switch tt.flow {
			case "edit", "music":
				m["inputs"] = M{"source": source}
			case "convert":
				m["inputs"] = M{"source": source, "target": source, "source_text": "test"}
			case "clone":
				m["inputs"] = M{"reference": source, "reference_text": "test"}
			}
			var stage string
			_, e := s.audioCpp(t.Context(), m, func(dir string, body M, _ string) ([]audioTrack, error) {
				stage = dir
				spec := audioSpec(str(m, "model"))
				args, e := (mediaModel{path: "model.gguf"}).localAudioArgs(spec, m, body)
				if e != nil || len(args) < 2 || args[1] != tt.task {
					t.Fatal(e, args)
				}
				for _, v := range tt.want {
					if !slices.Contains(args, v) {
						t.Errorf("missing %s %s", v, args)
					}
				}
				return []audioTrack{{"output", wav}}, nil
			})
			if e != nil {
				t.Fatal(e)
			}
			if stage == "" {
				t.Fatal("request not processed")
			}
			if _, e := os.Stat(stage); !os.IsNotExist(e) {
				t.Fatal("staged input retained")
			}
		})
	}
	for _, bad := range []M{{"config_file": "secret"}, {"voice_id": "../private"}, {"temperature": "--out"}, {"max_steps": 2e9}, {"session_option": "v"}, {"route": "other"}} {
		if validateAudioOptions(bad) == nil {
			t.Fatal(bad)
		}
	}
}
