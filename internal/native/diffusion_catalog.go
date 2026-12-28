package native

import (
	"path/filepath"
	"strings"
)

// One catalog drives selection, automatic detection, training, geometry
// checks and deployment. A nonzero cadence denotes a video pipeline.
type mediaFamily struct {
	name, label, repo                    string
	pipeline                             string
	resolution, multiple, cadence, first int
}

var mediaFamilies = []mediaFamily{
	{"sdxl", "SDXL", "stabilityai/stable-diffusion-xl-base-1.0", "StableDiffusionXLPipeline", 1024, 8, 0, 0},
	{"sd15", "SD 1.5", "stable-diffusion-v1-5/stable-diffusion-v1-5", "StableDiffusionPipeline", 512, 8, 0, 0},
	{
		"sd3",
		"Stable Diffusion 3.5",
		"stabilityai/stable-diffusion-3.5-medium",
		"StableDiffusion3Pipeline",
		1024,
		16,
		0,
		0,
	},
	{"flux", "FLUX.1", "black-forest-labs/FLUX.1-dev", "FluxPipeline", 1024, 16, 0, 0},
	{"flux.2-klein", "FLUX.2 Klein", "black-forest-labs/FLUX.2-klein-base-4B", "Flux2KleinPipeline", 1024, 16, 0, 0},
	{"flux.2-dev", "FLUX.2 Dev", "black-forest-labs/FLUX.2-dev", "Flux2Pipeline", 1024, 16, 0, 0},
	{
		"flux.3-klein-base",
		"FLUX.3 Klein",
		"black-forest-labs/flux-3-image-klein-base",
		"Flux3ModularPipeline",
		1024,
		16,
		0,
		0,
	},
	{"qwen-image", "Qwen Image", "Qwen/Qwen-Image", "QwenImagePipeline", 1024, 16, 0, 0},
	{"qwen-image-2.1", "Qwen Image 2.1", "Qwen/Qwen-Image-2.1", "QwenImage21Pipeline", 1024, 16, 0, 0},
	{"z-image", "Z-Image", "Tongyi-MAI/Z-Image-Turbo", "ZImagePipeline", 1024, 16, 0, 0},
	{"krea-2", "Krea 2", "krea/Krea-2-Raw", "Krea2Pipeline", 1024, 32, 0, 0},
	{"moss-image", "MOSS Image", "OpenMOSS-Team/MOSS-Image-SFT", "MOSSImagePipeline", 1024, 16, 0, 0},
	{
		"minimax-h3-image",
		"MiniMax H3 Image",
		"MiniMaxAI/MiniMax-H3-Image",
		"MiniMaxH3ImageModularPipeline",
		1024,
		32,
		0,
		0,
	},
	{"wan", "Wan 2.1", "Wan-AI/Wan2.1-T2V-1.3B-Diffusers", "WanPipeline", 480, 16, 4, 5},
	{"wan2.2-ti2v-5b", "Wan 2.2 TI2V 5B", "Wan-AI/Wan2.2-TI2V-5B-Diffusers", "WanPipeline", 480, 32, 4, 5},
	{"ltx-2", "LTX 2 / 2.3", "Lightricks/LTX-2", "LTX2Pipeline", 512, 32, 8, 9},
	{"ltx-2.5", "LTX 2.5", "Lightricks/LTX-2.5-Diffusers", "LTX2Pipeline", 512, 32, 8, 9},
	{"minimax-h3", "MiniMax H3", "MiniMaxAI/MiniMax-H3", "MiniMaxH3ModularPipeline", 768, 32, 17, 5},
}

var additionalBases = map[string][]string{
	"flux.2-klein": {"black-forest-labs/FLUX.2-klein-base-9B"},
	"qwen-image":   {"Qwen/Qwen-Image-2512", "unsloth/Qwen-Image-2512-unsloth-bnb-4bit"},
	"z-image":      {"Tongyi-MAI/Z-Image", "unsloth/Z-Image-Turbo-unsloth-bnb-4bit"},
	"krea-2":       {"krea/Krea-2-Turbo"},
	"moss-image":   {"OpenMOSS-Team/MOSS-Image-Base"},
	"ltx-2":        {"Lightricks/LTX-2.3"},
}

var deploymentBases = map[string]string{
	"black-forest-labs/FLUX.2-klein-base-4B":    "black-forest-labs/FLUX.2-klein-4B",
	"black-forest-labs/FLUX.2-klein-base-9B":    "black-forest-labs/FLUX.2-klein-9B",
	"black-forest-labs/flux-3-image-klein-base": "black-forest-labs/flux-3-image-klein",
	"Qwen/Qwen-Image-2.1":                       "Qwen/Qwen-Image-2.1-Turbo",
}

func (f mediaFamily) video() bool { return f.cadence > 0 }
func (f mediaFamily) validFrames(frames int) bool {
	return f.video() && frames >= f.first && frames <= 129 && (frames-f.first)%f.cadence == 0
}

func diffusionFamily(f mediaFamily) M {
	label := "DiT"
	if f.name == "sd15" || f.name == "sdxl" {
		label = "UNet"
	}
	defaults := M{
		"resolution": f.resolution, "train_batch_size": 1, "mixed_precision": "bf16",
		"base_precision": "bf16", "cache_latents": true, "bucketing": true,
	}
	repos := append([]string{f.repo}, additionalBases[f.name]...)
	deploy := M{}
	for _, repo := range repos {
		if alt := deploymentBases[repo]; alt != "" {
			deploy[repo] = alt
		}
	}
	item := M{
		"name": f.name, "label": f.label, "base_repos": repos, "default_base": f.repo, "deploy_bases": deploy,
		"resolution_multiple": f.multiple, "frame_stride": f.cadence, "min_frames": f.first,
		"precision_modes": []string{"bf16", "nf4", "int8"}, "recommended_precision": "bf16",
		"supports_bucketing": true, "supports_checkpoints": true, "supports_samples": true,
		"supports_compile": label == "DiT", "supports_block_swap": label == "DiT",
		"is_video": f.video(), "params": label, "defaults": defaults,
		"gated":     strings.HasPrefix(f.name, "flux") || f.name == "sd3" || strings.HasPrefix(f.name, "ltx-"),
		"vram_note": "使用独立 Diffusers 训练 " + label + " LoRA。大模型建议先选择小分辨率、单样本并启用梯度检查点。",
	}
	if f.video() {
		frames := 17
		if f.name == "minimax-h3" {
			frames = 22
		}
		defaults["num_frames"] = frames
		item["note"] = "按每段素材开头的指定帧数训练画面，整段共用裁剪和翻转参数。不会训练音轨。"
	}
	if f.name == "moss-image" {
		defaults["lora_target_modules"] = []string{"qkv", "proj"}
		item["precision_modes"] = []string{"bf16"}
		item["note"] = "MOSS 采用模型作者的自定义管线。检查并允许此版本后才可运行。"
	}
	return item
}

func familyByID(id string) mediaFamily {
	for _, f := range mediaFamilies {
		if f.name == id {
			return f
		}
	}
	return mediaFamily{}
}

func detectDiffusionFamily(base string) mediaFamily {
	id := strings.ToLower(filepath.Base(base))
	class := ""
	if filepath.IsAbs(base) {
		for _, name := range []string{"model_index.json", "modular_model_index.json"} {
			cfg := configAt(join(base, name))
			if class = str(cfg, "_class_name"); class != "" {
				if class == "WanPipeline" && cfg["expand_timesteps"] == true {
					return familyByID("wan2.2-ti2v-5b")
				}
				if class == "Flux3DistilledModularPipeline" {
					return familyByID("flux.3-klein-base")
				}
				break
			}
		}
	}
	for _, f := range mediaFamilies {
		if class != "" && class != f.pipeline {
			continue
		}
		for _, repo := range append([]string{f.repo}, additionalBases[f.name]...) {
			if strings.EqualFold(filepath.Base(repo), id) ||
				deploymentBases[repo] != "" && strings.EqualFold(filepath.Base(deploymentBases[repo]), id) {
				return f
			}
		}
	}
	if class != "" {
		for _, f := range mediaFamilies {
			if class == f.pipeline {
				return f
			}
		}
		return mediaFamily{}
	}
	id = strings.NewReplacer("_", "", "-", "", ".", "", " ", "").Replace(id)
	for _, row := range [][]string{
		{"flux.3-klein-base", "flux3"}, {"flux.2-klein", "flux2klein"}, {"flux.2-dev", "flux2"},
		{"qwen-image-2.1", "qwenimage21"}, {"qwen-image", "qwenimage"}, {"z-image", "zimage"}, {"krea-2", "krea2"},
		{"moss-image", "mossimage"}, {"minimax-h3-image", "minimaxh3image"}, {"minimax-h3", "minimaxh3"},
		{"wan2.2-ti2v-5b", "wan22ti2v"}, {"ltx-2.5", "ltx25"}, {"ltx-2", "ltx2"},
		{"sdxl", "sdxl", "diffusionxl"}, {"sd15", "sd15", "diffusionv1", "stablediffusionpipeline"},
		{"sd3", "sd3", "diffusion3"}, {"flux", "flux"}, {"wan", "wan"},
	} {
		for _, part := range row[1:] {
			if strings.Contains(id, part) {
				return familyByID(row[0])
			}
		}
	}
	return mediaFamily{}
}
