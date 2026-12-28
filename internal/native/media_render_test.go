package native

import (
	"bytes"
	"image"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestVisualPipelineOptions(t *testing.T) {
	if os.Getenv("BQTRAIN_TORCH_TEST") != "1" {
		t.Skip("uses a local torch environment with Diffusers")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_OFFLINE", "1")
	s := testService(t)
	s.training.device = "cpu"
	model := join(t.TempDir(), "tiny-sd")
	cmd := exec.CommandContext(
		t.Context(),
		s.TrainingPython(),
		"-IB",
		filepath.Join("..", "..", "scripts", "tiny_sd.py"),
		model,
		"control",
	)
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
	status := mediaResponse(t, s, "POST", imageAPI+"load", M{"model_path": model, "engine": "diffusers"})
	if status["family"] != "sd15" {
		t.Fatal(status)
	}
	count := 0
	produce := func(options M) *image.NRGBA {
		t.Helper()
		for k, v := range (M{"seed": 19, "steps": 5, "width": 64, "height": 64, "prompt": "a", "guidance": 2.5, "live_preview": true}) {
			options[k] = v
		}
		var preview bool
		b, e := s.localImage(t.Context(), s.selectedMedia("image"), options, func(event M) {
			if str(event, "preview") != "" {
				preview = true
			}
		})
		if e != nil {
			t.Fatal(e)
		}
		if !preview {
			t.Fatal("missing preview")
		}
		p, e := png.Decode(bytes.NewReader(b))
		if e != nil {
			t.Fatal(e)
		}
		count++
		t.Log("render", count, p.Bounds())
		dst := image.NewNRGBA(p.Bounds())
		for y := 0; y < p.Bounds().Dy(); y++ {
			for x := 0; x < p.Bounds().Dx(); x++ {
				dst.Set(x, y, p.At(x, y))
			}
		}
		return dst
	}
	a := produce(M{"sampler": "euler"})
	b := produce(M{"sampler": "dpmpp_2m", "schedule_type": "karras", "cfg_interval_end": .6, "cfg_rescale": .2})
	if bytes.Equal(a.Pix, b.Pix) {
		t.Fatal("schedule did not affect generation")
	}
	c := produce(M{"sampler": "euler", "variation_seed": 15, "variation_strength": .55})
	if bytes.Equal(a.Pix, c.Pix) {
		t.Fatal("variation did not affect generation")
	}
	control := M{"id": join(model, "controlnet"), "image": testShape(t), "control_type": "canny", "strength": 1}
	first := produce(M{"sampler": "euler", "controlnet": control})
	control["control_type"] = "passthrough"
	second := produce(M{"sampler": "euler", "controlnet": control})
	if bytes.Equal(first.Pix, second.Pix) || bytes.Equal(first.Pix, a.Pix) {
		t.Fatal("control image not used")
	}
	inpaint := produce(
		M{
			"sampler":             "euler",
			"init_image":          testShape(t),
			"mask_image":          testShape(t),
			"mask_blur":           2,
			"inpaint_only_masked": true,
			"inpaint_padding":     7,
			"strength":            1,
		},
	)
	if bytes.Equal(a.Pix, inpaint.Pix) {
		t.Fatal("no inpaint")
	}
	cfg := M{
		"model_path":         model,
		"engine":             "diffusers",
		"transformer_quant":  "int8",
		"text_encoder_quant": "int8",
		"attention_backend":  "sdpa",
		"speed_mode":         "eager",
	}
	status = mediaResponse(t, s, "POST", imageAPI+"load", cfg)
	if obj(status["tuning"])["transformer_quant"] != "int8" {
		t.Fatal(status)
	}
	quantized := produce(M{"sampler": "euler"})
	if bytes.Equal(a.Pix, quantized.Pix) {
		t.Fatal("quantization not applied")
	}
}

func TestRenderFamilies(t *testing.T) {
	for _, f := range inferenceFamilies {
		if familyByID(f.name).name != "" || detectRenderFamily(f.repo) != f {
			t.Fatal("wrong training or generation catalog", f)
		}
		if f.video() {
			d := renderDefaults(f)
			n := num(d, "num_frames")
			if n < f.first || (n-f.first)%f.cadence != 0 || n > num(d, "max_num_frames") {
				t.Fatal(f, d)
			}
		}
	}
	for _, f := range mediaFamilies {
		if detectRenderFamily(f.repo).name != f.name {
			t.Fatal(f.repo)
		}
	}
	for _, f := range []string{"wan", "wan2.2-ti2v-5b", "minimax-h3", "cosmos3-nano", "wan2.2-i2v-a14b"} {
		model := mediaModel{exe: "diffusers", family: f}
		if e := videoConditioning(model, M{"continuation_video": "x", "last_frame": "x"}); e == nil {
			t.Fatal(f)
		}
		if e := videoConditioning(model, M{"continuation_video": "x"}); (e == nil) != (f == "cosmos3-nano") {
			t.Fatal(f, e)
		}
		if e := videoConditioning(model, M{"reference_images": []any{"x"}}); e == nil {
			t.Fatal(f)
		}
		if f == "minimax-h3" {
			model.h3Task = "ref2va"
			if e := videoConditioning(model, M{"reference_images": []any{"x"}}); e != nil {
				t.Fatal(e)
			}
		}
	}
}

func TestMediaGridPresets(t *testing.T) {
	s := testService(t)
	p := imageAPI + "presets"
	base := M{"steps": 7, "negative": "no text", "width": 512, "height": 512}
	item := M{"name": "封面", "settings": base}
	saved := mediaResponse(t, s, "POST", p, item)
	item = obj(list(saved["items"])[0])
	if str(item, "id") == "" || len(list(mediaResponse(t, s, "GET", videoAPI+"presets", nil)["items"])) != 0 {
		t.Fatal(item)
	}
	stale := item["version"]
	item["name"] = "图标"
	updated := mediaResponse(t, s, "POST", p, item)
	if obj(list(updated["items"])[0])["version"] == stale {
		t.Fatal(updated)
	}
	item["remove"] = true
	mediaCall(t, s, "POST", p, item, 400)
	for _, invalid := range []M{{"provider_id": "external"}, {"steps": 0}, {"token": "private"}, {"loras": []string{"/host"}}, {"prompt": M{"key": "test"}}} {
		mediaCall(t, s, "POST", p, M{"name": "other", "settings": invalid}, 400)
	}
	item = obj(list(updated["items"])[0])
	item["remove"] = true
	if len(list(mediaResponse(t, s, "POST", p, item)["items"])) != 0 {
		t.Fatal("remove")
	}
}

func TestDiffusersVideoDevice(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BQTRAIN_VIDEO_ALLOW_CPU", "1")
	s := testService(t)
	for _, device := range []string{"cuda", "rocm", "xpu", "mlx"} {
		s.training.device = device
		if err := s.checkVideoDevice(); err != nil {
			t.Fatal(device, err)
		}
	}
	s.training.device = "cpu"
	model := t.TempDir()
	if err := os.WriteFile(join(model, "model_index.json"), []byte(`{"_class_name":"WanPipeline","transformer_2":["diffusers"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	const reason = "本机 Diffusers 视频生成需要硬件加速，无法使用 CPU"
	for _, op := range []string{"download-plan", "load"} {
		r := mediaCall(t, s, "POST", videoAPI+op, M{"model_path": model, "engine": "diffusers"}, 400)
		if !strings.Contains(r.Body.String(), reason) {
			t.Fatal(r.Body.String())
		}
	}
	selected := mediaModel{family: "wan2.2-t2v-a14b", path: model}
	if _, err := s.runDiffusers(t.Context(), selected, "video", t.TempDir(), M{}, nil); err == nil || err.Error() != reason {
		t.Fatal("CPU render", err)
	}
	member := testService(t)
	member.BindMember(s, "member")
	member.training.device = "cuda"
	if member.checkVideoDevice() == nil {
		t.Fatal("member bypassed host device check")
	}
}

func TestRenderingBenchmarks(t *testing.T) {
	if os.Getenv("BQTRAIN_TORCH_TEST") != "1" {
		t.Skip("local Diffusers test with tiny image and video pipelines")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_OFFLINE", "1")
	s := testService(t)
	for _, kind := range []string{"image", "video"} {
		t.Run(kind, func(t *testing.T) {
			if kind == "image" {
				device := s.training.device
				s.training.device = "cpu"
				defer func() { s.training.device = device }()
			} else if s.checkVideoDevice() != nil {
				t.Skip("Diffusers video requires an accelerator")
			}
			root := t.TempDir()
			api, op, path := imageAPI, "batching/race", join(root, "sd15")
			args := []string{"-IB", filepath.Join("..", "..", "scripts", "tiny_sd.py"), path}
			if kind == "video" {
				api, op, path = videoAPI, "fused-guidance/race", join(root, "wan2.2-ti2v-5b")
				args = []string{"-IB", filepath.Join("..", "..", "scripts", "tiny_flow.py"), root, "extended"}
			}
			if b, e := exec.CommandContext(t.Context(), s.TrainingPython(), args...).CombinedOutput(); e != nil {
				t.Fatal(e, string(b))
			}
			status := mediaResponse(t, s, "POST", api+"load", M{"model_path": path, "engine": "diffusers"})
			data := M{
				"expected_load_id": status["load_id"],
				"prompt":           "a",
				"negative_prompt":  "b",
				"guidance":         2.5,
				"steps":            3,
				"width":            64,
				"height":           64,
				"num_frames":       5,
				"fps":              12,
				"seed":             37,
			}
			if kind == "image" {
				data["batch_size"] = 2
				data["prompts"] = []string{"a", "b"}
			}
			result := mediaResponse(t, s, "POST", api+op, data)
			if mediaFloat(result, "speedup", 0) <= 0 || mediaFloat(result, "mean_absolute_error", 2) > .02 ||
				num(result, "samples") < 2 {
				t.Fatal(result)
			}
			t.Log(result)
			if kind == "image" {
				data["combine_batch"] = true
				output := mediaResponse(t, s, "POST", api+"generate", data)
				records := list(output["images"])
				if len(records) != 2 || num(obj(records[0]), "coalesced_batch_size") != 2 ||
					obj(records[1])["prompt"] != "b" ||
					num(obj(records[1]), "seed") != 38 {
					t.Fatal(output)
				}
			}
		})
	}
}

func TestMediaGridWeights(t *testing.T) {
	parts, e := parseVisualPrompt(`(red [blue]:1.5) BREAK \(sky\)`)
	if e != nil || len(parts) != 5 || parts[0].Text != "red " || parts[0].Weight != 1.5 ||
		math.Abs(parts[1].Weight-1.5/1.1) > 1e-6 ||
		!parts[3].Break ||
		parts[4].Text != " (sky)" {
		t.Fatal(parts, e)
	}
	if _, e = parseVisualPrompt("(huge:1e+50) (sky:33)"); e == nil {
		t.Fatal("extreme weights")
	}
	if _, e = parseVisualPrompt(strings.Repeat("(", 27)); e == nil {
		t.Fatal("too deep")
	}
}
func TestPromptEncoding(t *testing.T) {
	if os.Getenv("BQTRAIN_TORCH_TEST") != "1" {
		t.Skip("using local tiny CLIP and SDXL models")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_OFFLINE", "1")
	s := testService(t)
	s.training.device = "cpu"
	model := join(t.TempDir(), "tiny-sd")
	cmd := exec.CommandContext(
		t.Context(),
		s.TrainingPython(),
		"-IB",
		join("..", "..", "scripts", "tiny_sd.py"),
		model,
		"control",
	)
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
	vec := join(model, "tiny-vector.safetensors")
	if !embeddingFile(vec) || embeddingFile(join(model, "unet", "diffusion_pytorch_model.safetensors")) {
		t.Fatal("file type")
	}
	for _, family := range []string{"sd15", "sdxl"} {
		t.Run(family, func(t *testing.T) {
			path := model
			if family == "sdxl" {
				path = join(model, "xl")
			}
			status := mediaResponse(t, s, "POST", imageAPI+"load", M{"model_path": path, "engine": "diffusers"})
			if status["family"] != family {
				t.Fatal(status)
			}
			sample := func(text string, embed bool) []byte {
				t.Helper()
				options := M{
					"seed":            38,
					"steps":           3,
					"width":           64,
					"height":          64,
					"prompt":          text,
					"negative_prompt": "b",
					"guidance":        3.0,
				}
				if embed {
					options["embeddings"] = []any{M{"id": vec, "token": "<color>"}}
				}
				b, e := s.localImage(t.Context(), s.selectedMedia("image"), options, nil)
				if e != nil {
					t.Fatal(e)
				}
				return b
			}
			base := sample("a b", false)
			stronger := sample("(a:1.8) [b]", false)
			extended := sample("a BREAK "+strings.Repeat("b ", 26)+" <color>", true)
			if bytes.Equal(base, stronger) || bytes.Equal(base, extended) {
				t.Fatal("prompt embeddings not applied")
			}
		})
	}
}
