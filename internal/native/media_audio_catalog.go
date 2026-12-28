package native

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"bqtrain/internal/engines"
)

// Only install the selected file from the shared audio.cpp repository.
// A model identifier, family, operation or GGUF suffix supplied by a client
// cannot select a different loader or introduce an arbitrary local path.
type audioPackage struct {
	name, label, family, stem   string
	precisions, flows, speakers string
}

var audioPackages = []audioPackage{
	{
		"kokoro-82m",
		"Kokoro 82M",
		"kokoro_tts",
		"Kokoro-82M-GGUF/kokoro-82m",
		"q8_0 bf16 multilingual-q8_0",
		"speak",
		"zf_xiaobei zf_xiaoni zf_xiaoxiao zf_xiaoyi zm_yunjian zm_yunxi zm_yunxia zm_yunyang af_heart af_alloy af_aoede af_bella af_jessica af_kore af_nicole af_nova af_river af_sarah af_sky am_adam am_echo am_eric am_fenrir am_liam am_michael am_onyx am_puck am_santa bf_alice bf_emma bf_isabella bf_lily bm_daniel bm_fable bm_george bm_lewis ef_dora em_alex em_santa ff_siwis hf_alpha hf_beta hm_omega hm_psi if_sara im_nicola jf_alpha jf_gongitsune jf_nezumi jf_tebukuro jm_kumo pf_dora pm_alex pm_santa",
	},
	{
		"piper-en-us-lessac",
		"Piper · Lessac",
		"piper_tts",
		"Piper-TTS-GGUF/piper-en-us-lessac-medium",
		"orig",
		"speak",
		"",
	},
	{
		"kitten-tts-mini",
		"KittenTTS Mini",
		"kitten_tts",
		"KittenTTS-GGUF/kitten-tts-mini-0.8",
		"orig",
		"speak",
		"Bella Jasper Luna Bruno Rosie Hugo Kiki Leo",
	},
	{"inflect-micro-v2", "Inflect Micro v2", "inflect_v2", "Inflect-Micro-v2-GGUF/inflect-micro-v2", "orig", "speak", ""},
	{
		"supertonic-3",
		"Supertonic 3",
		"supertonic",
		"Supertonic-3-GGUF/supertonic-3",
		"q8_0 f16 orig",
		"speak",
		"F1 F2 F3 F4 F5 M1 M2 M3 M4 M5",
	},
	{
		"pocket-tts-en",
		"Pocket TTS · English",
		"pocket_tts",
		"PocketTTS-GGUF/english/pocket-tts-english",
		"q8_0 bf16",
		"speak clone",
		"alba anna azelma bill_boerst caro_davy charles cosette eponine estelle eve fantine george giovanni jane javert jean juergen lola marius mary michael paul peter_yearsley rafael stuart_bell vera",
	},
	{
		"moss-tts-nano",
		"MOSS TTS Nano",
		"moss_tts_nano",
		"MOSS-TTS-Nano-100M-GGUF/moss-tts-nano-100m",
		"q8_0 bf16",
		"speak clone",
		"",
	},
	{"voxcpm2", "VoxCPM2", "voxcpm2", "VoxCPM2-GGUF/voxcpm2", "q8_0 bf16 orig", "speak clone", ""},
	{
		"chatterbox-turbo",
		"Chatterbox Turbo",
		"chatterbox_turbo",
		"Chatterbox-Turbo-GGUF/chatterbox-turbo",
		"q8_0",
		"speak",
		"",
	},
	{"chatterbox", "Chatterbox", "chatterbox", "Chatterbox-GGUF/chatterbox", "q8_0 f16", "clone convert", ""},
	{
		"qwen3-tts-1.7b-customvoice",
		"Qwen3 TTS 1.7B · CustomVoice",
		"qwen3_tts",
		"Qwen3-TTS-12Hz-1.7B-CustomVoice-GGUF/qwen3-tts-12hz-1.7b-customvoice",
		"q8_0 bf16",
		"speak",
		"Vivian Serena Uncle_Fu Dylan Eric Ryan Aiden Ono_Anna Sohee",
	},
	{
		"qwen3-tts-1.7b-voicedesign",
		"Qwen3 TTS 1.7B · VoiceDesign",
		"qwen3_tts",
		"Qwen3-TTS-12Hz-1.7B-VoiceDesign-GGUF/qwen3-tts-12hz-1.7b-voicedesign",
		"q8_0 bf16",
		"speak",
		"",
	},
	{
		"qwen3-tts-0.6b-base",
		"Qwen3 TTS 0.6B · Base",
		"qwen3_tts",
		"Qwen3-TTS-12Hz-0.6B-Base-GGUF/qwen3-tts-12hz-0.6b-base",
		"q8_0 bf16",
		"clone",
		"",
	},
	{
		"qwen3-tts-1.7b-base",
		"Qwen3 TTS 1.7B · Base",
		"qwen3_tts",
		"Qwen3-TTS-12Hz-1.7B-Base-GGUF/qwen3-tts-12hz-1.7b-base",
		"q8_0_v2 bf16 orig",
		"clone",
		"",
	},
	{
		"firered-audio",
		"FireRedAudio",
		"firered_audio",
		"FireRedAudio-GGUF/firered-audio",
		"q8_0 orig",
		"speak clone edit",
		"",
	},
	{"dots-tts-edit", "DotTTS Edit", "dots_tts", "DotTTS-Edit-GGUF/dots-tts-edit", "q8_0 bf16", "edit", ""},
	{"vevo2", "Vevo2", "vevo2", "Vevo2-GGUF/vevo2", "q8_0 f16 orig", "convert edit", ""},
	{"seed-vc", "Seed-VC", "seed_vc", "SeedVC-MLX-GGUF/seed-vc-mlx", "q8_0 f16 orig", "convert", ""},
	{"htdemucs", "HTDemucs · 4 轨", "htdemucs", "HTDemucs-GGUF/htdemucs", "q8_0 f16", "separate", ""},
	{
		"htdemucs-6stems",
		"HTDemucs · 6 轨",
		"htdemucs_6stems",
		"HTDemucs-6stems-GGUF/htdemucs-6stems",
		"q8_0 f16",
		"separate",
		"",
	},
	{"bs-roformer-sw", "BS-RoFormer SW", "bs_roformer", "BS-RoFormer-SW-GGUF/bs-roformer-sw", "q8_0 f32", "separate", ""},
	{
		"mel-band-roformer",
		"Mel-Band RoFormer",
		"mel_band_roformer",
		"Mel-Band-RoFormer-GGUF/mel-band-roformer",
		"q8_0 f16",
		"separate",
		"",
	},
	{
		"ace-step-1.5-turbo",
		"ACE-Step 1.5 Turbo",
		"ace_step",
		"ACE-Step1.5-GGUF/turbo/ace-step-1.5-turbo",
		"q8_0 bf16",
		"music",
		"",
	},
	{
		"ace-step-1.5-base",
		"ACE-Step 1.5 Base",
		"ace_step",
		"ACE-Step1.5-GGUF/base/ace-step-1.5-base",
		"q8_0 bf16",
		"music",
		"",
	},
	{
		"stable-audio-3-small-music",
		"Stable Audio 3 Small · Music",
		"stable_audio",
		"Stable-Audio-3-Small-Music-GGUF/stable-audio-3-small-music",
		"q8_0 f16",
		"music",
		"",
	},
	{
		"stable-audio-3-small-sfx",
		"Stable Audio 3 Small · SFX",
		"stable_audio",
		"Stable-Audio-3-Small-SFX-GGUF/stable-audio-3-small-sfx",
		"q8_0 f16",
		"music",
		"",
	},
	{
		"stable-audio-3-medium",
		"Stable Audio 3 Medium",
		"stable_audio",
		"Stable-Audio-3-Medium-GGUF/stable-audio-3-medium",
		"q8_0 f16",
		"music",
		"",
	},
}

func (a audioPackage) id() string { return "audiocpp-" + a.name }
func (a audioPackage) supports(flow string) bool {
	return slices.Contains(strings.Fields(a.flows), flow)
}
func (a audioPackage) filename(v string) string {
	if a.name == "" {
		return ""
	}
	choices := strings.Fields(a.precisions)
	if v == "" {
		v = choices[0]
	}
	if !slices.Contains(choices, strings.ToLower(v)) {
		return ""
	}
	return a.stem + "-" + strings.ToLower(v) + ".gguf"
}
func (a audioPackage) files(variant string) []string {
	file := a.filename(variant)
	if file == "" {
		return nil
	}
	files := []string{file}
	if a.family == "pocket_tts" {
		for _, voice := range strings.Fields(a.speakers) {
			files = append(files, "PocketTTS-GGUF/english/embeddings/"+voice+".safetensors")
		}
	}
	return files
}
func (a audioPackage) ready(path string) bool {
	if path == "" {
		return false
	}
	if a.family == "pocket_tts" {
		for _, voice := range strings.Fields(a.speakers) {
			if !pathExists(join(filepath.Dir(path), "embeddings", voice+".safetensors")) {
				return false
			}
		}
	}
	return true
}
func audioSpec(id string) audioPackage {
	for _, a := range audioPackages {
		if a.id() == id {
			return a
		}
	}
	return audioPackage{}
}

func (s *Service) allowAudioPackage() bool {
	if s.member == nil {
		return s.owner()
	}
	grant, err := s.member.grant()
	return err == nil && grant.allowsModel("", audioRepo)
}

func (s *Service) audioPackagesCatalog() []M {
	if !s.allowAudioPackage() {
		return nil
	}
	available := s.audioCLI() != ""
	rows := make([]M, 0, len(audioPackages))
	for _, a := range audioPackages {
		variants := strings.Fields(a.precisions)
		installed := []string{}
		for _, v := range variants {
			if a.ready(s.cachedMedia(audioRepo, a.filename(v))) {
				installed = append(installed, v)
			}
		}
		task := "tts"
		switch {
		case a.supports("music"):
			task = "music"
		case a.supports("separate"):
			task = "sep"
		case !a.supports("speak"):
			task = "audio"
		}
		entry := M{
			"id":                  a.id(),
			"display_name":        a.label,
			"kind":                "audio",
			"engine":              engines.Audio,
			"family":              a.family,
			"workflows":           strings.Fields(a.flows),
			"task":                task,
			"voices":              strings.Fields(a.speakers),
			"variants":            variants,
			"downloaded_variants": installed,
			"downloaded":          len(installed) > 0,
			"available":           available,
		}
		if !available {
			entry["unsupported_reason"] = "请先在推理引擎中安装 audio.cpp，或配置 audiocpp_cli。"
		}
		rows = append(rows, entry)
	}
	return rows
}

func (s *Service) audioModel(r *http.Request, m M, load *mediaLoad, model *mediaModel) (M, error) {
	id := strings.TrimSpace(str(m, "model_path"))
	plan := M{"total_bytes": 0, "required_bytes": 0, "entries": []M{}}
	if id == systemSpeech && mediaBinary("say") != "" {
		if model != nil {
			model.exe = "say"
		}
		return plan, nil
	}
	if !s.allowAudioPackage() {
		return nil, noAccess
	}
	spec := audioSpec(id)
	variant := strings.ToLower(str(m, "gguf_variant"))
	file := spec.filename(variant)
	if file == "" {
		return nil, errors.New("未知的音频模型或量化版本，请从目录中选择")
	}
	if variant == "" {
		variant = strings.Fields(spec.precisions)[0]
	}
	device := str(m, "device")
	if device == "" || device == "default" {
		device = "auto"
	}
	if device != "auto" && device != "cpu" {
		return nil, errors.New("请选择自动或 CPU")
	}
	if s.audioCLI() == "" {
		if load != nil {
			return nil, errors.New("请先安装 audio.cpp 或配置 audiocpp_cli")
		}
		plan["incompatible_reason"] = "缺少 audio.cpp，请先到推理引擎页安装。"
	}
	path := s.cachedMedia(audioRepo, file)
	if !spec.ready(path) {
		source, err := s.modelOrigin(r, audioRepo, str(m, "hub_source"))
		if err != nil {
			return nil, err
		}
		files := spec.files(variant)
		if load == nil {
			x, err := source.manifest(r.Context())
			if err != nil {
				return nil, err
			}
			selection, err := x.plan("@audio", "", files)
			if err != nil {
				return nil, err
			}
			size := planSize(selection)
			plan["revision"], plan["hub_source"] = x.SHA, source.source
			plan["required_bytes"] = size
			if path != "" {
				for _, f := range files {
					p := s.cachedMedia(audioRepo, f)
					if info, err := os.Stat(p); err == nil &&
						strings.Contains(filepath.ToSlash(p), "/snapshots/"+x.SHA+"/") {
						size -= info.Size()
					}
				}
			}
			plan["total_bytes"] = max(0, size)
			plan["entries"] = []M{{"repo_id": audioRepo, "bytes": size, "files": files}}
			return plan, nil
		}
		allowed := list(m["download_files"])
		rev := str(m, "revision")
		if m["download"] != true || !slices.EqualFunc(allowed, files, func(v any, f string) bool { return v == f }) ||
			!revision.MatchString(rev) ||
			str(m, "hub_source") != source.source {
			return nil, errors.New("缺少音频模型文件，请重新检查并确认下载")
		}
		scope := fmt.Sprintf("@audio-%x", sha256.Sum256([]byte(file)))
		d, shared, err := s.startDownload(source, audioRepo, scope, "", "", "media", "", rev, files)
		if err != nil {
			return nil, err
		}
		if err = s.awaitMedia(r.Context(), load, d, shared); err != nil {
			return nil, err
		}
		path = s.cachedMedia(audioRepo, file)
		if !spec.ready(path) {
			return nil, errors.New("未找到已下载的音频模型，请重试")
		}
	}
	if err := checkMediaWeight(path, false); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	size := info.Size()
	for _, name := range spec.files(variant)[1:] {
		p := join(filepath.Dir(path), "embeddings", filepath.Base(name))
		if e := checkMediaWeight(p, false); e != nil {
			return nil, e
		}
		f, e := os.Stat(p)
		if e != nil {
			return nil, e
		}
		size += f.Size()
	}
	plan["required_bytes"] = size
	if model != nil {
		model.exe, model.family, model.path, model.memory = engines.Audio, spec.family, path, device
		model.tuning = M{"variant": variant, "voices": strings.Fields(spec.speakers)}
	}
	return plan, nil
}
