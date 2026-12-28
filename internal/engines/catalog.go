package engines

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

const (
	VLLM     = "vllm"
	SGLang   = "sglang"
	Strata   = "strata"
	ExLlama  = "exllamav3"
	FastFlow = "flm"
	Lemonade = "lemonade"
	Audio    = "audiocpp"
	Whisper  = "whispercpp"
)

func IDs() []string          { return []string{VLLM, SGLang, ExLlama, Strata, FastFlow, Lemonade} }
func Managed(id string) bool { return Server(id) || id == Audio || id == Whisper }
func Server(id string) bool {
	switch id {
	case VLLM, SGLang, ExLlama, Strata, FastFlow, Lemonade:
		return true
	}
	return false
}
func NPU(id string) bool { return id == FastFlow || id == Lemonade }

type Platform struct {
	OS, Arch, Device string
	ROCm7            bool
}

func Host(device string) Platform {
	p := Platform{OS: runtime.GOOS, Arch: runtime.GOARCH, Device: device}
	if runtime.GOOS == "linux" && device != "cuda" {
		if _, e := os.Stat("/dev/kfd"); e == nil {
			p.Device = "rocm"
		}
		v, _ := os.ReadFile("/opt/rocm/.info/version")
		p.ROCm7 = strings.HasPrefix(strings.TrimSpace(string(v)), "7.")
	}
	if device == "cpu" && runtime.GOOS == "windows" {
		if _, e := exec.LookPath("amd-smi.exe"); e == nil {
			p.Device = "rocm"
		}
	}
	return p
}

type Release struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Version       string `json:"version"`
	Profile       string `json:"profile"`
	Reason        string `json:"reason,omitempty"`
	Size          int64  `json:"size,omitempty"`
	WSL           bool   `json:"wsl,omitempty"`
	Python        string `json:"python,omitempty"`
	System        string `json:"system"`
	entry, script string
	pkg, phonemes archive
}

const strataRelease = "https://github.com/Niko1221/Strata/releases/download/v0.2.44/strata-control-0.1.96-"
const flmRelease = "https://github.com/ROCm/FastFlowLM/releases/download/v1.0.17/fastflowlm_1.0.17_"
const lemonadeRelease = "https://github.com/lemonade-sdk/lemonade/releases/download/v2026.52.0/"
const tabbyRev = "263a74089a418e02405573278d215287511dbe5d"

func (p Platform) Release(id string) Release {
	r := Release{ID: id, System: p.OS, Profile: p.OS + "-" + p.Arch}
	if p.Arch != "amd64" || p.OS != "windows" && p.OS != "linux" {
		r.Reason = "需要 64 位 Windows 或 Linux（x86-64）"
	}
	switch id {
	case Audio, Whisper:
		return p.mediaRelease(id)
	case VLLM, SGLang, ExLlama:
		r.Name = "vLLM"
		r.Python = "3.13"
		r.Version = "0.35.0"
		r.Profile += "-cu130"
		r.entry = "runtime/bin/python"
		r.WSL = p.OS == "windows" && id != ExLlama
		if id == SGLang {
			r.Name = "SGLang"
			r.Python = "3.12" // outlines-core 0.1.26 publishes Linux wheels for CPython through 3.12.
			r.Version = "1.0.0"
		}
		if id == ExLlama {
			r.Name = "ExLlamaV3 · TabbyAPI"
			r.Version = tabbyRev[:12]
			r.pkg = archive{
				"https://codeload.github.com/theroyallab/tabbyAPI/tar.gz/" + tabbyRev,
				"65deeb0022e54411cea1b0dae04646c7425be256b1993e453afb09e759be85e3",
				"tabbyAPI-" + tabbyRev,
				890538,
			}
			r.script = "main.py"
			if p.OS == "windows" {
				r.entry = "runtime/Scripts/python.exe"
			}
		}
		if id == VLLM && p.Device == "rocm" {
			r.Python = "3.12"
			r.Version = "0.34.0"
			r.Profile = p.OS + "-" + p.Arch + "-rocm100"
			if p.ROCm7 || r.WSL {
				r.Version = "0.30.0"
				r.Profile = p.OS + "-" + p.Arch + "-rocm723"
			}
		} else if p.Device != "cuda" && r.Reason == "" {
			r.Reason = "需要可用的 NVIDIA GPU"
			if id == VLLM {
				r.Reason = "需要 NVIDIA 或 ROCm GPU"
			}
		}
	case Strata:
		r.Name = "Strata"
		r.Version = "0.1.96"
		r.entry = "python/bin/python3"
		r.script = "strata.py"
		switch p.OS {
		case "darwin":
			if p.Arch == "arm64" {
				r.Reason = ""
			}
			r.pkg = archive{
				strataRelease + "macos-arm64.tar.gz",
				"ec973c6e35226eaca1e309f55d138c27cfd93e536f79ea2e50b40456757ce4f0",
				"",
				44373437,
			}
		case "windows":
			r.entry = "python/python.exe"
			r.pkg = archive{
				strataRelease + "windows-x86_64.zip",
				"cd2e3e106de2966cc3253ea78a8e2ef0875873ea7d688e53c040b566c0d47a21",
				"",
				64210729,
			}
		case "linux":
			r.pkg = archive{
				strataRelease + "linux-x86_64.tar.gz",
				"44ed657d2937d18c30d934616429eb80455b0022ce7f9cb01dc7719a65bfdc88",
				"",
				97197199,
			}
		}
		if r.Reason == "" && p.OS != "darwin" && p.Device != "cuda" && p.Device != "rocm" {
			r.Reason = "需要 NVIDIA 或 AMD GPU"
		}
	case FastFlow:
		r.Name = "FastFlowLM · AMD NPU"
		r.Version = "1.0.17"
		r.entry = "flm"
		r.pkg = archive{
			flmRelease + "linux.tar.gz",
			"476fb9b4c6ad3c24f318424fb8769ba1fac0da155e4239d31928c1c013b27045",
			"",
			79314981,
		}
		if p.OS == "windows" {
			r.entry = "flm.exe"
			r.pkg = archive{
				flmRelease + "windows_amd64.zip",
				"1cfa27b8663189ec5f3e51fef097b007dc8401fed9a3e6db4c1a86eb9b6f7ec5",
				"",
				67482834,
			}
		}
	case Lemonade:
		r.Name = "Lemonade · AMD ONNX"
		r.Version = "2026.52.0"
		dir := "lemonade-embeddable-2026.52.0-windows-x64"
		r.entry = "lemond.exe"
		r.pkg = archive{
			lemonadeRelease + dir + ".zip",
			"190020b0171979c163836604721decc310f8d01094de8c566f0ed9fcf17a62c2",
			dir,
			10712426,
		}
		if p.OS != "windows" {
			r.Reason = "AMD ONNX 需要 Windows x64 和 XDNA 2 NPU"
		}
	default:
		r.Reason = "未知引擎"
	}
	if r.Python == "" {
		r.Size = r.pkg.size
	}
	return r
}
