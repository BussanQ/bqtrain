package hostenv

import (
	"cmp"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

type TrainingFlavor struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func TrainingFlavors() []TrainingFlavor { return flavors(runtime.GOOS, runtime.GOARCH) }
func flavors(system, arch string) []TrainingFlavor {
	choices := []TrainingFlavor{{"auto", "自动检测"}}
	if system == "darwin" && arch == "arm64" {
		choices = append(choices, TrainingFlavor{"mlx", "Apple MLX 与 PyTorch"})
	}
	if system == "linux" || system == "windows" {
		if arch == "amd64" || system == "linux" && arch == "arm64" {
			choices = append(
				choices,
				TrainingFlavor{"cuda", "NVIDIA CUDA 13.0"},
				TrainingFlavor{"cuda128", "NVIDIA CUDA 12.8"},
			)
		}
		if arch == "amd64" {
			if system == "linux" {
				choices = append(choices, TrainingFlavor{"rocm", "AMD ROCm 7.2"})
			}
			choices = append(choices, TrainingFlavor{"xpu", "Intel XPU"})
		}
	}
	return append(choices, TrainingFlavor{"cpu", "CPU · PyTorch"})
}
func detectedTrainingFlavor() string {
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		return "mlx"
	}
	if _, e := exec.LookPath("nvidia-smi"); e == nil {
		return "cuda"
	}
	if runtime.GOOS == "linux" {
		if _, e := os.Stat("/dev/kfd"); e == nil {
			return "rocm"
		}
		if _, e := os.Stat("/dev/accel/accel0"); e == nil {
			if b, e := os.ReadFile("/sys/class/accel/accel0/device/vendor"); e == nil &&
				strings.TrimSpace(string(b)) == "0x8086" {
				return "xpu"
			}
		}
		for _, p := range []string{"/sys/module/xe", "/sys/module/i915"} {
			if _, e := os.Stat(p); e == nil {
				if _, e = exec.LookPath("xpu-smi"); e == nil {
					return "xpu"
				}
			}
		}
	}
	for _, name := range []string{"xpu-smi", "xpu-smi.exe"} {
		if _, e := exec.LookPath(name); e == nil {
			return "xpu"
		}
	}
	return "cpu"
}
func ResolveTrainingFlavor(key string) (string, error) {
	if key == "" || key == "auto" {
		key = detectedTrainingFlavor()
		if !slices.ContainsFunc(TrainingFlavors(), func(f TrainingFlavor) bool { return f.ID == key }) {
			return "cpu", nil
		}
	}
	for _, v := range TrainingFlavors() {
		if v.ID == key {
			return key, nil
		}
	}
	return "", errors.New("当前平台不支持选择的训练环境")
}

const baseCheck = "import datasets, safetensors, transformers, torch, peft, trl, diffusers, laya"
const core = "unsloth==2026.12.16"
const zoo = "unsloth_zoo==2026.12.13"

func trainingPackages(flavor, system string) ([]string, []string, string) {
	packages := strings.Fields(
		"datasets>=4.6,<5 laya==0.3.5 safetensors tokenizers sentencepiece tensorboard tensorboardX httpx gguf>=0.19 einops accelerate peft>=0.18 diffusers>=0.42 pillow av ftfy soundfile scipy s3fs wandb sentence-transformers transformers==5.18.0 trl==1.20.0",
	)
	check := baseCheck
	var only []string
	torch := "torch==2.14.1"
	backend := map[string]string{"cuda": "cu130", "cuda128": "cu128", "rocm": "rocm7.2", "xpu": "xpu", "cpu": "cpu"}[flavor]
	if backend != "" && system != "darwin" {
		packages = append(packages, "--torch-backend", backend)
	}
	if flavor == "cuda128" {
		torch = "torch==2.11.0"
	}
	packages = append(packages, torch, "torchvision")
	if flavor != "cpu" {
		check = "from unsloth import FastDecisionModel, DecisionTrainer; " + baseCheck
		if system == "windows" && flavor == "cuda" {
			packages = append(
				packages,
				"torchao @ https://files.pythonhosted.org/packages/c4/4d/485477bb8f05bd501016059c6d8abd742f830cb1b24ab7704e086c7cc35a/torchao-0.18.0-py3-none-any.whl#sha256=5c2b4485341bf28b7fed2c4fc95b9f298e209f41685350f067de85527a05585e",
			)
		} else if system == "windows" && flavor == "cuda128" {
			packages = append(packages, "torchao @ https://files.pythonhosted.org/packages/c9/37/ef37ca885265e5f79a168616767dd416a3cea1cc3b28bb6b503ce4a5b652/torchao-0.17.0-py3-none-any.whl#sha256=02eba449036715b9ae784fbaa1a6f97994bb7b0421ce92d1d5d1c08e5bd6d349")
		} else if flavor == "cuda128" {
			packages = append(packages, "torchao==0.17.0")
		} else {
			packages = append(packages, "torchao==0.18.0")
		}
	}
	switch flavor {
	case "mlx":
		packages = append(packages, "mlx==0.33.0", "mlx-lm==0.32.2", "mlx-vlm==0.8.6", core, zoo)
		check += ", mlx_lm, mlx_lm.tuner, mlx_vlm, torchao"
	case "cuda", "cuda128":
		packages = append(packages, core, zoo, "bitsandbytes")
		check += "; assert torch.cuda.is_available() and torch.version.cuda, 'NVIDIA CUDA unavailable'"
	case "rocm", "xpu":
		// The default Linux wheel metadata requests CUDA-only xformers and
		// Triton. Install the accelerator-specific Torch build and its Triton
		// first, then the pure Unsloth libraries without replacing either.
		packages = append(
			packages,
			strings.Fields(
				"tyro protobuf wheel packaging psutil numpy tqdm hf_transfer cut_cross_entropy msgspec structlog json5 nest-asyncio typer>=0.19,<0.29 pydantic rich pyyaml bitsandbytes>=0.49 certifi>=2026.10.19",
			)...)
		only = []string{core, zoo}
		if flavor == "rocm" {
			check += "; assert torch.version.hip and torch.cuda.is_available(), 'AMD ROCm unavailable'"
		} else {
			check += "; assert torch.xpu.is_available(), 'Intel XPU unavailable'"
		}
	}
	check += "; import importlib.util; assert importlib.util.find_spec('studio') is None"
	return packages, only, check
}
func InstalledTrainingFlavor(python string) string {
	if python == "" {
		return ""
	}
	dir := filepath.Dir(filepath.Dir(python))
	if !strings.HasPrefix(filepath.Base(dir), "training-") {
		return ""
	}
	data, _ := os.ReadFile(filepath.Join(dir, "bqtraining"))
	if len(data) > 64 {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// Keep completed environments selectable for a rollback. In-progress and
// user-supplied interpreters are never accepted by an installation ID.
type TrainingEnvironment struct {
	ID      string `json:"id"`
	Python  string `json:"python"`
	Backend string `json:"backend"`
	Created int64  `json:"created"`
}

func Environments(root string) []TrainingEnvironment {
	envs := filepath.Join(root, "envs")
	items, _ := os.ReadDir(envs)
	out := []TrainingEnvironment{}
	for _, d := range items {
		if !d.IsDir() || !strings.HasPrefix(d.Name(), "training-") || d.Type()&os.ModeSymlink != 0 {
			continue
		}
		py := venvPython(filepath.Join(envs, d.Name()))
		if !executable(py) {
			continue
		}
		backend := InstalledTrainingFlavor(py)
		st, e := d.Info()
		if e != nil || backend == "" {
			continue
		}
		out = append(
			out,
			TrainingEnvironment{ID: d.Name(), Python: py, Backend: backend, Created: st.ModTime().UnixMilli()},
		)
	}
	slices.SortFunc(out, func(a, b TrainingEnvironment) int { return cmp.Compare(b.Created, a.Created) })
	return out
}
