package native

import (
	"path/filepath"
	"slices"
	"strings"
)

// These architectures have inference pipelines only. Do not offer them as
// training bases until the matching training objective is available.
var inferenceFamilies = []mediaFamily{
	{"flux-kontext", "FLUX.1 Kontext", "black-forest-labs/FLUX.1-Kontext-dev", "FluxKontextPipeline", 1024, 16, 0, 0},
	{"qwen-edit", "Qwen Image Edit", "Qwen/Qwen-Image-Edit", "QwenImageEditPipeline", 1024, 16, 0, 0},
	{"qwen-edit-plus", "Qwen Image Edit Plus", "Qwen/Qwen-Image-Edit-2511", "QwenImageEditPlusPipeline", 1024, 16, 0, 0},
	{"qwen-layered", "Qwen Image Layered", "Qwen/Qwen-Image-Layered", "QwenImageLayeredPipeline", 1024, 16, 0, 0},
	{"lumina2", "Lumina 2", "Alpha-VLLM/Lumina-Image-2.0", "Lumina2Pipeline", 1024, 16, 0, 0},
	{"chroma", "Chroma 1 HD", "lodestones/Chroma1-HD", "ChromaPipeline", 1024, 16, 0, 0},
	{"hidream", "HiDream I1", "HiDream-ai/HiDream-I1-Dev", "HiDreamImagePipeline", 1024, 16, 0, 0},
	{
		"hunyuan-image",
		"Hunyuan Image 2.1",
		"hunyuanvideo-community/HunyuanImage-2.1-Diffusers",
		"HunyuanImagePipeline",
		1024,
		16,
		0,
		0,
	},
	{"ideogram4", "Ideogram 4", "ideogram-ai/ideogram-4-nf4-diffusers", "Ideogram4Pipeline", 1024, 32, 0, 0},
	{"wan2.2-t2v-a14b", "Wan 2.2 A14B 文生视频", "Wan-AI/Wan2.2-T2V-A14B-Diffusers", "WanPipeline", 480, 16, 4, 5},
	{
		"wan2.2-i2v-a14b",
		"Wan 2.2 A14B 图生视频",
		"Wan-AI/Wan2.2-I2V-A14B-Diffusers",
		"WanImageToVideoPipeline",
		480,
		16,
		4,
		5,
	},
	{
		"hunyuan-video",
		"Hunyuan Video 1.5",
		"hunyuanvideo-community/HunyuanVideo-1.5-Diffusers-480p_t2v",
		"HunyuanVideo15Pipeline",
		480,
		32,
		4,
		5,
	},
	{"cosmos3-nano", "Cosmos 3 Nano", "nvidia/Cosmos3-Nano", "Cosmos3OmniPipeline", 480, 16, 4, 5},
	{"cosmos3-edge", "Cosmos 3 Edge", "nvidia/Cosmos3-Edge", "Cosmos3OmniPipeline", 480, 16, 4, 5},
}

var generationBases = map[string][]string{
	"sdxl":           {"stabilityai/sdxl-turbo"},
	"flux":           {"black-forest-labs/FLUX.1-schnell", "black-forest-labs/FLUX.1-Krea-dev"},
	"qwen-edit-plus": {"Qwen/Qwen-Image-Edit-2509"},
	"hidream":        {"HiDream-ai/HiDream-I1-Fast", "HiDream-ai/HiDream-I1-Full"},
	"ideogram4":      {"ideogram-ai/Ideogram-4.6-dev"},
	"wan":            {"Wan-AI/Wan2.1-T2V-14B-Diffusers", "fastvideo/FastWan2.1-T2V-1.3B-Diffusers"},
	"wan2.2-ti2v-5b": {"fastvideo/FastWan2.2-TI2V-5B-FullAttn-Diffusers"},
	"hunyuan-video":  {"hunyuanvideo-community/HunyuanVideo-1.5-Diffusers-720p_t2v"},
}

func renderFamily(name string) mediaFamily {
	for _, f := range inferenceFamilies {
		if name == f.name {
			return f
		}
	}
	return familyByID(name)
}

func detectRenderFamily(id string) mediaFamily {
	if filepath.IsAbs(id) {
		for _, name := range []string{"modular_model_index.json", "model_index.json"} {
			cfg := configAt(join(id, name))
			class := str(cfg, "_class_name")
			switch class {
			case "WanPipeline":
				if len(list(cfg["transformer_2"])) > 0 && list(cfg["transformer_2"])[0] != nil {
					return renderFamily("wan2.2-t2v-a14b")
				}
				continue
			case "Cosmos3OmniPipeline", "Cosmos3OmniDiffusersPipeline", "Cosmos3OmniModularPipeline":
				if v := list(cfg["sound_tokenizer"]); len(v) > 0 && v[0] != nil {
					return renderFamily("cosmos3-nano")
				}
				return renderFamily("cosmos3-edge")
			case "MiniMaxH3ImageModularPipeline", "MiniMaxH3ImagePipeline":
				return renderFamily("minimax-h3-image")
			case "MiniMaxH3ModularPipeline":
				return renderFamily("minimax-h3")
			case "Flux3DistilledModularPipeline":
				return renderFamily("flux.3-klein-base")
			}
			for _, f := range inferenceFamilies {
				if class == f.pipeline {
					return f
				}
			}
		}
	}
	for _, f := range inferenceFamilies {
		if strings.EqualFold(filepath.Base(id), filepath.Base(f.repo)) {
			return f
		}
	}
	for name, repos := range generationBases {
		if slices.ContainsFunc(
			repos,
			func(v string) bool { return strings.EqualFold(filepath.Base(id), filepath.Base(v)) },
		) {
			return renderFamily(name)
		}
	}
	return detectDiffusionFamily(id)
}

func renderDefaults(f mediaFamily) M {
	d := M{"resolution_multiple": f.multiple, "default_resolution": []int{f.resolution, f.resolution}}
	if f.video() {
		d["num_frames"], d["fps"] = obj(diffusionFamily(f)["defaults"])["num_frames"], 24
		d["frame_step"], d["min_num_frames"], d["max_num_frames"] = f.cadence, f.first, 129
		if strings.HasPrefix(f.name, "cosmos3-") {
			d["max_num_frames"] = 241
			d["num_frames"] = 81
		}
		if f.name == "minimax-h3" {
			d["num_frames"] = 124
			d["max_num_frames"] = 345
		}
		if f.resolution == 480 {
			d["default_resolution"] = []int{832, 480}
		}
	}
	return d
}
