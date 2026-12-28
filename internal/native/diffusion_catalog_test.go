package native

import (
	"net/http/httptest"
	"os"
	"testing"
)

func TestDiffusionFamilies(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range mediaFamilies {
		t.Run(f.name, func(t *testing.T) {
			if seen[f.name] || f.pipeline == "" || f.multiple == 0 || f.resolution%f.multiple != 0 {
				t.Fatal(f)
			}
			seen[f.name] = true
			for _, base := range append([]string{f.repo}, additionalBases[f.name]...) {
				if got := detectDiffusionFamily(base); got.name != f.name {
					t.Fatalf("识别 %s 为 %s", base, got.name)
				}
				if next := deploymentBases[base]; next != "" && detectDiffusionFamily(next).name != f.name {
					t.Fatal(next)
				}
			}
			defaults := obj(diffusionFamily(f)["defaults"])
			if f.video() &&
				(!f.validFrames(num(defaults, "num_frames")) || f.validFrames(f.first-1) || f.validFrames(f.first+1) || f.validFrames(130)) {
				t.Fatal(f, defaults)
			}
		})
	}
	if len(seen) < 18 {
		t.Fatal(seen)
	}
	dir := t.TempDir()
	if err := os.WriteFile(join(dir, "model_index.json"), []byte(`{"_class_name":"WanPipeline","expand_timesteps":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if f := detectDiffusionFamily(dir); f.name != "wan2.2-ti2v-5b" {
		t.Fatal(f)
	}
	s := &Service{}
	if !s.usePipeline(M{"model_path": dir}) || s.usePipeline(M{"model_path": dir, "engine": "sd_cpp"}) {
		t.Fatal(dir)
	}
	if _, e := s.mediaPlan(httptest.NewRequest("POST", "/", nil), "image", M{"model_path": dir}); e == nil {
		t.Fatal("视频当作图片加载")
	}
	if e := validateDiffusionReview(familyByID("moss-image"), M{"_code_review": M{"source": "forged"}}); e == nil {
		t.Fatal("未授权自定义管线")
	}
}

func TestDiffusionPlanDevices(t *testing.T) {
	state := trainingState{device: "cuda", cards: []M{{"index": 0}, {"index": 1}, {"index": 2}}}
	req := M{"base_model": "Qwen/Qwen-Image", "model_family": "qwen-image", "num_gpus": float64(2)}
	plan, e := state.plan(req)
	if e != nil || plan["mode"] != "ddp" || num(plan, "world_size") != 2 || encode(plan["gpu_ids"]) != "[0,1]" ||
		req["gpu_ids"] != nil {
		t.Fatal(plan, req, e)
	}
	req["num_gpus"] = float64(4)
	if _, e := state.plan(req); e == nil {
		t.Fatal("未检查扩散训练的 GPU 数")
	}
}
