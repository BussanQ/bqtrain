package native

import (
	"errors"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strings"
)

// Only a plain text-to-image job can become one model batch. Per-cell input
// processing, adapters and seed selection still belong to the Go scheduler.
type renderBatch struct {
	Prompts []string `json:"prompts"`
	Seeds   []int    `json:"seeds"`
}
type renderExperiment struct {
	benchmark bool
	batch     *renderBatch
	response  M
}

func batchEligible(model mediaModel, m M) error {
	if model.exe != "diffusers" || str(m, "provider_id") != "" ||
		!slices.Contains(
			[]string{
				"sd15",
				"sdxl",
				"sd3",
				"flux",
				"flux.2-dev",
				"flux.2-klein",
				"qwen-image",
				"qwen-image-2.1",
				"z-image",
				"lumina2",
				"chroma",
				"krea-2",
			},
			model.family,
		) {
		return errors.New("当前对照需要支持批处理的本地文生图管线")
	}
	for _, k := range []string{"init_image", "mask_image", "detailer", "hires", "upscale", "xy", "controlnet", "variation_strength", "localized_edit"} {
		if m[k] != nil {
			return errors.New("请移除参考素材、对照和后处理选项后再合批")
		}
	}
	if len(list(m["reference_images"])) > 0 {
		return errors.New("合批仅适用于纯文字输入")
	}
	return nil
}
func newImageBatch(m M, count int) (*renderBatch, error) {
	if count < 2 || count > 16 {
		return nil, errors.New("每个批次可合并 2 到 16 张图片")
	}
	out := &renderBatch{}
	for i := range count {
		prompt := str(m, "prompt")
		if prompts := list(m["prompts"]); i < len(prompts) {
			prompt, _ = prompts[i].(string)
		}
		if len(prompt) > 64<<10 || strings.TrimSpace(prompt) == "" {
			return nil, errors.New("批次中有无效提示词")
		}
		seed := num(m, "seed")
		if seeds := list(m["seeds"]); i < len(seeds) {
			item := M{"seed": seeds[i]}
			if seeds[i] == nil || visualRange(item, "seed", -1, 9007199254740991, true) != nil {
				return nil, errors.New("批次中有无效的种子")
			}
			seed = num(item, "seed")
		} else if m["seed"] == nil || seed < 0 {
			seed = -1
		} else {
			seed += i
		}
		if seed < 0 {
			seed = rand.IntN(2147483647)
		}
		out.Seeds = append(out.Seeds, seed)
		out.Prompts = append(out.Prompts, prompt)
	}
	return out, nil
}
func (s *Service) compareRendering(r *http.Request, kind string, m M) (M, error) {
	if r.Method != "POST" || !s.owner() || !slices.Contains([]string{"image", "video"}, kind) {
		return nil, noAccess
	}
	if e := validateVisual(kind, m); e != nil {
		return nil, e
	}
	model := s.selectedMedia(kind)
	if model.exe != "diffusers" || model.id == "" || str(m, "provider_id") != "" ||
		str(m, "expected_load_id") != model.token {
		return nil, errors.New("请重新选用本机 Diffusers 管线")
	}
	if s.member != nil {
		return nil, noAccess
	}
	trial := &renderExperiment{benchmark: true}
	if kind == "image" {
		if e := batchEligible(model, m); e != nil {
			return nil, e
		}
		batch, e := newImageBatch(m, max(2, num(m, "batch_size")))
		if e != nil {
			return nil, e
		}
		trial.batch = batch
	} else {
		if !strings.HasPrefix(model.family, "wan") || mediaFloat(m, "guidance", 5) <= 1 {
			return nil, errors.New("请选择 Wan 模型，引导强度大于 1")
		}
		if e := videoConditioning(model, m); e != nil {
			return nil, e
		}
	}
	if str(model.tuning, "transformer_cache") != "" && model.tuning["transformer_cache"] != "off" {
		return nil, errors.New("测速前请关闭 Transformer 缓存，避免复用中间结果")
	}
	ctx, end, e := s.mediaTask(r.Context(), "render-compare", "")
	if e != nil {
		return nil, e
	}
	defer end()
	dir, e := os.MkdirTemp("", "bq-benchmark-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(dir)
	req := maps.Clone(m)
	if mediaFloat(req, "seed", -1) < 0 {
		req["seed"] = rand.IntN(2147483647)
	}
	req["_experiment"] = trial
	req["live_preview"] = false
	if _, e = s.runSD(ctx, model, kind, dir, req, func(M) {}); e != nil {
		return nil, e
	}
	if trial.response == nil || mediaFloat(trial.response, "baseline", 0) <= 0 ||
		mediaFloat(trial.response, "candidate", 0) <= 0 {
		return nil, errors.New("未获得有效的实测结果")
	}
	trial.response["seed"] = req["seed"]
	if trial.batch != nil {
		trial.response["seeds"] = trial.batch.Seeds
	}
	return trial.response, nil
}
