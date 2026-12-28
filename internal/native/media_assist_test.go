package native

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testShape(t *testing.T) string {
	t.Helper()
	p := image.NewRGBA(image.Rect(0, 0, 176, 128))
	for y := range 128 {
		for x := range 176 {
			if (x-76)*(x-76)+(y-64)*(y-64) < 39*39 {
				p.Set(x, y, color.RGBA{230, 24, 10, 255})
			} else {
				p.Set(x, y, color.RGBA{220, 220, 220, 255})
			}
		}
	}
	var buf bytes.Buffer
	if e := png.Encode(&buf, p); e != nil {
		t.Fatal(e)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}
func TestPublicMaskSegmenter(t *testing.T) {
	if os.Getenv("BQTRAIN_MASK_TEST") != "1" {
		t.Skip("opt-in public CLIPSeg weights test")
	}
	testPublicSegmenter(t, assistCatalog[0])
}

func TestPublicSAM31(t *testing.T) {
	if os.Getenv("BQTRAIN_SAM31_TEST") != "1" {
		t.Skip("opt-in public SAM 3.1 weights test")
	}
	testPublicSegmenter(t, assistCatalog[1])
}

func testVisualService(t *testing.T) *Service {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", "")
	t.Setenv("HF_TOKEN", "")
	t.Setenv("HF_HUB_OFFLINE", "0")
	s := testService(t)
	if cache := os.Getenv("BQTRAIN_TEST_MODEL_CACHE"); filepath.IsAbs(cache) {
		if e := os.MkdirAll(cache, 0700); e != nil {
			t.Fatal(e)
		}
		s.cfg.CacheDir = cache
	}
	return s
}
func testPublicSegmenter(t *testing.T, a assistPackage) {
	t.Helper()
	s := testVisualService(t)
	const route = "inference/images/segment"
	req := M{"id": a.ID}
	plan := agentAPI(t, s, "POST", route+"/plan", req, 200)
	if !slices.Contains(list(plan["files"]), any("model.safetensors")) || strings.Contains(encode(plan), ".bin") {
		t.Fatal(plan)
	}
	t.Log(str(plan, "revision"), num(plan, "bytes"))
	if s.assistReady(a) == "" {
		plan["confirmed"] = true
		agentAPI(t, s, "POST", route+"/download", plan, 200)
	}
	agentAPI(t, s, "POST", route+"/warm", req, 200)
	for i := range 2 {
		out := agentAPI(
			t,
			s,
			"POST",
			route,
			M{"id": a.ID, "image": testShape(t), "threshold": .35, "prompt": "red circle", "invert": i == 1},
			200,
		)
		if status := agentAPI(t, s, "GET", route+"/status", nil, 200); status["warming"] != a.ID ||
			status["ready"] != true {
			t.Fatal(status)
		}
		if num(out, "width") != 176 || num(out, "height") != 128 ||
			!strings.HasPrefix(str(out, "mask"), "data:image/png;base64,") {
			t.Fatal("invalid mask")
		}
		raw, e := mediaBase64(str(out, "mask"), mediaPictureMax)
		if e != nil {
			t.Fatal(e)
		}
		img, e := decodeMediaImage(raw)
		if e != nil {
			t.Fatal(e)
		}
		intersection, union := 0, 0
		for y := range 128 {
			for x := range 176 {
				yes := (x-76)*(x-76)+(y-64)*(y-64) < 39*39
				pix, _, _, _ := img.At(x, y).RGBA()
				selected := (pix > 0x8000) == (i == 0)
				if yes && selected {
					intersection++
				}
				if yes || selected {
					union++
				}
			}
		}
		iou := float64(intersection) / float64(union)
		if iou < .85 {
			t.Fatal("bad detection", iou)
		}
		t.Log("coverage", out["coverage"], "IoU", iou)
	}
	agentAPI(t, s, "POST", route+"/release", M{}, 200)
	if status := agentAPI(t, s, "GET", route+"/status", nil, 200); status["busy"] != false || status["ready"] != false {
		t.Fatal(status)
	}
}
func TestMediaEnhancer(t *testing.T) {
	s := testService(t)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m M
		if e := json.NewDecoder(r.Body).Decode(&m); e != nil ||
			!strings.Contains(encode(m["messages"]), "data:image/png;") ||
			m["tools"] != nil ||
			m["stream"] != false {
			t.Error(e)
		}
		fmt.Fprint(
			w,
			encode(
				M{
					"choices": []M{
						{"message": M{"role": "assistant", "content": "<think>draft</think> A red circle in sunlight."}},
					},
				},
			),
		)
	}))
	defer mock.Close()
	s.mu.Lock()
	s.models = []*server{{id: "demo", file: "local", base: mock.URL, vision: true, alias: "fixture"}}
	s.mu.Unlock()
	request := M{"model": "demo", "prompt": "Round", "reference_images": []any{testShape(t)}}
	result := agentAPI(t, s, "POST", "inference/images/prompt-upsampler/preview", request, 200)
	if result["enhanced_prompt"] != "A red circle in sunlight." {
		t.Fatal(result)
	}
	targets, e := maskPrompt("- sky\ntree\ndog")
	if e != nil || len(targets) != 3 || targets[0]["name"] != "tree" || targets[2]["exclude"] != true {
		t.Fatal(targets, e)
	}
	if _, e = maskPrompt("-sky"); e == nil {
		t.Fatal("exclusion only")
	}
}

func TestLocalPromptEnhancer(t *testing.T) {
	if os.Getenv("BQTRAIN_PUP_TEST") != "1" {
		t.Skip("uses public FLUX.3 Klein Q4_K_M and a local llama-server")
	}
	bin, err := exec.LookPath("llama-server")
	if err != nil {
		t.Fatal(err)
	}
	s := testVisualService(t)
	s.cfg.LlamaDir = filepath.Dir(bin)
	a := assistCatalog[3]
	const route = "inference/images/prompt-upsampler"
	req := M{"id": a.ID}
	if s.assistReady(a) == "" {
		plan := agentAPI(t, s, "POST", route+"/plan", req, 200)
		t.Log(str(plan, "revision"), num(plan, "bytes"))
		plan["confirmed"] = true
		agentAPI(t, s, "POST", route+"/download", plan, 200)
	}
	for range 2 {
		agentAPI(t, s, "POST", route+"/warm", req, 200)
	}
	status := agentAPI(t, s, "GET", route+"/status", nil, 200)
	if status["ready"] != true || status["warming"] != a.ID {
		t.Fatal(status)
	}
	for _, vision := range []bool{false, true} {
		input := M{"id": a.ID, "prompt": "A red circle on a light gray card.", "target": "image"}
		if vision {
			input["reference_images"] = []any{testShape(t)}
		}
		result := agentAPI(t, s, "POST", route+"/preview", input, 200)
		answer := str(result, "enhanced_prompt")
		if len(answer) < 40 || !strings.Contains(strings.ToLower(answer), "red") || strings.Contains(answer, "<think>") {
			t.Fatal(answer)
		}
		t.Log("vision", vision, "length", len(answer))
	}
	agentAPI(t, s, "POST", route+"/release", req, 200)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.models) != 0 {
		t.Fatal("owned model not released")
	}
}
func TestBorrowedPromptEnhancer(t *testing.T) {
	s := testService(t)
	const route = "inference/images/prompt-upsampler"
	srv := &server{id: "existing", file: "existing", engine: "llama.cpp", pid: 4242}
	s.mu.Lock()
	s.models = []*server{srv}
	s.mu.Unlock()
	s.media.mu.Lock()
	h := s.media.helpers["prompt-upsampler"]
	h.warmFile, h.warmPID, h.variant = srv.file, srv.pid, "flux-q4"
	s.media.mu.Unlock()
	agentAPI(t, s, "POST", route+"/release", M{}, 200)
	if status := agentAPI(t, s, "GET", route+"/status", nil, 200); status["ready"] != false {
		t.Fatal(status)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.resident("existing") != srv {
		t.Fatal("a borrowed model must survive release")
	}
}

func TestPublicUpscale(t *testing.T) {
	if os.Getenv("BQTRAIN_UPSCALE_TEST") != "1" {
		t.Skip("opt-in public Swin2SR weight test")
	}
	s := testVisualService(t)
	const base = "inference/images/upscale"
	for _, a := range assistCatalog {
		if a.Tool != "upscale" {
			continue
		}
		plan := agentAPI(t, s, "POST", base+"/plan", M{"id": a.ID}, 200)
		t.Log(a.ID, plan["bytes"], plan["revision"])
		if s.assistReady(a) == "" {
			plan["confirmed"] = true
			agentAPI(t, s, "POST", base+"/download", plan, 200)
		}
		got := agentAPI(t, s, "POST", base, M{"id": a.ID, "image": testShape(t), "scale": 2}, 200)
		f, _, e := s.openMedia("image", str(got, "id"))
		if e != nil {
			t.Fatal(e)
		}
		picture, e := png.Decode(f)
		f.Close()
		if e != nil || picture.Bounds().Dx() != 352 || picture.Bounds().Dy() != 256 {
			t.Fatal(got, e)
		}
		red, green, _, _ := picture.At(152, 128).RGBA()
		r, g, _, _ := picture.At(2, 2).RGBA()
		if red < green*2 || r < 32768 || g < 32768 {
			t.Fatal("unexpected colors", red, green, r, g)
		}
	}
}
func TestMediaGridEdit(t *testing.T) {
	s := testService(t)
	file := testShape(t)
	standard := agentAPI(t, s, "POST", "inference/images/upscale", M{"id": "lanczos", "image": file, "scale": 1.5}, 200)
	if num(standard, "width") != 264 || num(standard, "height") != 192 {
		t.Fatal(standard)
	}
	overlay := image.NewGray(image.Rect(0, 0, 176, 128))
	overlay.SetGray(76, 64, color.Gray{255})
	mask, e := layerPNG(overlay)
	if e != nil {
		t.Fatal(e)
	}
	m := M{"init_image": file, "workflow": "edit", "localized_edit": M{"mode": "paint", "image": mask}}
	if e = s.prepareSource(t.Context(), mediaModel{}, m, nil); e != nil {
		t.Fatal(e)
	}
	img, e := mediaRaster(str(m, "init_image"))
	if e != nil {
		t.Fatal(e)
	}
	_, a, _, _ := img.At(76, 64).RGBA()
	_, b, _, _ := img.At(77, 64).RGBA()
	if a < 65000 || b > 16000 {
		t.Fatal("paint altered another pixel", a, b)
	}
	m = M{
		"init_image":       file,
		"workflow":         "edit",
		"localized_edit":   M{"mode": "mask", "image": mask},
		"reference_images": []any{file},
	}
	if e = s.prepareSource(t.Context(), mediaModel{}, m, nil); e != nil || list(m["reference_images"])[0] != mask ||
		list(m["reference_images"])[1] != file {
		t.Fatal("mask order", e)
	}
}

func TestDetailPass(t *testing.T) {
	if os.Getenv("BQTRAIN_MASK_TEST") != "1" || os.Getenv("BQTRAIN_TORCH_TEST") != "1" {
		t.Skip("requires CLIPSeg and the CPU diffusion environment")
	}
	s := testVisualService(t)
	s.training.device = "cpu"
	const base = "inference/images/segment"
	if s.assistReady(assistCatalog[0]) == "" {
		plan := agentAPI(t, s, "POST", base+"/plan", M{"id": "clipseg"}, 200)
		plan["confirmed"] = true
		agentAPI(t, s, "POST", base+"/download", plan, 200)
	}
	model := join(t.TempDir(), "sd15")
	cmd := exec.CommandContext(t.Context(), s.TrainingPython(), "-IB", join("..", "..", "scripts", "tiny_sd.py"), model)
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
	mediaResponse(t, s, "POST", imageAPI+"load", M{"model_path": model, "engine": "diffusers"})
	source, e := mediaBase64(testShape(t), mediaPictureMax)
	if e != nil {
		t.Fatal(e)
	}
	opts := M{
		"model":       "clipseg",
		"targets":     "red circle:1",
		"crop_factor": 2,
		"confidence":  .35,
		"guide_size":  64,
		"max_size":    64,
		"steps":       3,
		"denoise":     1,
		"dilation":    0,
		"feather":     0,
	}
	req := M{"detailer": opts, "prompt": "a", "seed": 10}
	raw, e := s.improveImage(t.Context(), s.selectedMedia("image"), req, source, func(M) {})
	if e != nil || num(req, "_detail_count") != 1 {
		t.Fatal(e, req)
	}
	img, e := decodeMediaImage(raw)
	if e != nil {
		t.Fatal(e)
	}
	original, e := decodeMediaImage(source)
	if e != nil {
		t.Fatal(e)
	}
	check := agentAPI(
		t,
		s,
		"POST",
		base,
		M{"id": "clipseg", "image": testShape(t), "threshold": .35, "prompt": "red circle:1"},
		200,
	)
	selection, e := mediaRaster(str(check, "mask"))
	if e != nil {
		t.Fatal(e)
	}
	changed, leaked := 0, 0
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			if color.RGBAModel.Convert(img.At(x, y)) != color.RGBAModel.Convert(original.At(x, y)) {
				changed++
				value, _, _, _ := selection.At(x, y).RGBA()
				if value < 0x8000 {
					leaked++
				}
			}
		}
	}
	if changed < 4200 || leaked != 0 {
		t.Fatal(changed, leaked)
	}
	t.Log("changed", changed, "outside", leaked)
}
