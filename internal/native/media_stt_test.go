package native

import (
	"os"
	"strings"
	"testing"
	"time"
)

func testSpeechDownload(t *testing.T, s *Service, engine, id string) M {
	t.Helper()
	cfg := M{"model": id, "engine": engine, "device": "cpu"}
	cfg["preview"] = true
	plan := mediaResponse(t, s, "POST", audioAPI+"stt/download", cfg)
	if len(list(plan["files"])) == 0 || num(plan, "total_bytes") <= 0 {
		t.Fatal(plan)
	}
	delete(cfg, "preview")
	cfg["revision"], cfg["hub_source"] = plan["revision"], plan["hub_source"]
	response := mediaResponse(t, s, "POST", audioAPI+"stt/download", cfg)
	for response["downloading"] == true {
		time.Sleep(200 * time.Millisecond)
		response = mediaResponse(
			t,
			s,
			"GET",
			audioAPI+"stt/download-status?download_id="+str(response, "download_id"),
			nil,
		)
	}
	if response["cancelled"] == true || str(response, "error") != "" {
		t.Fatal(response)
	}
	t.Log("checked", id, engine, num(response, "bytes_total"))
	return cfg
}

func TestSpeechPackages(t *testing.T) {
	if os.Getenv("BQTRAIN_STT_TEST") != "1" {
		t.Skip("opt-in download and test with synthetic speech")
	}
	s := testVisualService(t)
	for _, item := range []struct{ engine, id string }{{"transformers", "tiny"}, {"audiocpp", "audiocpp-moonshine-tiny"}, {"mtmd", "Qwen3-ASR-0.6B"}, {"gguf", "tiny"}} {
		t.Run(item.engine, func(t *testing.T) {
			cfg := testSpeechDownload(t, s, item.engine, item.id)
			if os.Getenv("BQTRAIN_STT_FETCH_ONLY") == "1" {
				return
			}
			wav, e := os.ReadFile(os.Getenv("BQTRAIN_SPEECH_FIXTURE"))
			if e != nil {
				t.Fatal(e)
			}
			mediaResponse(t, s, "POST", audioAPI+"stt/load", cfg)
			status := mediaResponse(t, s, "GET", audioAPI+"stt/status", nil)
			if obj(status[item.engine])["loaded_model"] != item.id {
				t.Fatal(status)
			}
			body := mediaResponse(
				t,
				s,
				"POST",
				audioAPI+"transcribe/raw?timestamps=true&language=en&engine="+item.engine+"&model="+item.id,
				wav,
			)
			transcript := strings.ToLower(str(body, "text"))
			if !strings.Contains(transcript, "hello") || !strings.Contains(transcript, "speech") {
				t.Fatal(transcript)
			}
			t.Log("tokens", len(strings.Fields(transcript)), "segments", len(list(body["segments"])))
			mediaCall(
				t,
				s,
				"POST",
				audioAPI+"transcribe/raw?load_id=expired&engine="+item.engine+"&model="+item.id,
				wav,
				400,
			)
			if item.engine == "audiocpp" {
				input := mediaResponse(t, s, "POST", audioAPI+"inputs?name=sample.wav", wav)
				prompt := mediaResponse(t, s, "POST", audioAPI+"inputs/"+str(input, "id")+"/transcribe", M{})
				if !strings.Contains(strings.ToLower(str(prompt, "text")), "hello") {
					t.Fatal(prompt)
				}
			}
			mediaResponse(t, s, "POST", audioAPI+"stt/unload?engine="+item.engine+"&model="+item.id, M{})
			if obj(mediaResponse(t, s, "GET", audioAPI+"stt/status", nil)[item.engine])["loaded_model"] != nil {
				t.Fatal("still selected")
			}
		})
	}
}

func TestSpeechDiarization(t *testing.T) {
	if os.Getenv("BQTRAIN_DIAR_TEST") != "1" {
		t.Skip("uses a public Sortformer model and synthetic speech")
	}
	s := testVisualService(t)
	testSpeechDownload(t, s, "diarization", "sortformer")
	wav, e := os.ReadFile(os.Getenv("BQTRAIN_SPEECH_FIXTURE"))
	if e != nil {
		t.Fatal(e)
	}
	input := mediaResponse(t, s, "POST", audioAPI+"inputs", wav)
	for _, engine := range []string{"transformers", "gguf", "audiocpp"} {
		model := "tiny"
		if engine == "audiocpp" {
			model = "audiocpp-moonshine-tiny"
		}
		cfg := testSpeechDownload(t, s, engine, model)
		mediaResponse(t, s, "POST", audioAPI+"stt/load", cfg)
		data := mediaResponse(
			t,
			s,
			"POST",
			audioAPI+"transcribe/source",
			M{"model": model, "engine": engine, "speakers": true, "language": "en", "source": M{"input_id": input["id"]}},
		)
		saved := mediaResponse(t, s, "GET", audioAPI+"transcripts/"+str(data, "id"), nil)
		parts := list(saved["segments"])
		if len(list(saved["speakers"])) != 2 || len(parts) < 3 ||
			obj(parts[0])["speaker"] != obj(parts[len(parts)-1])["speaker"] ||
			!strings.Contains(strings.ToLower(str(saved, "text")), "hello") {
			t.Fatal(engine, saved)
		}
		if end := mediaFloat(obj(parts[len(parts)-1]), "end", 0); end < 13 || end > 17 {
			t.Fatal("segment timing", end)
		}
		t.Log(engine, "segments", len(parts), "speakers", len(list(saved["speakers"])))
	}
}
