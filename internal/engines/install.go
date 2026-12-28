package engines

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"bqtrain/internal/hostenv"
)

func corePackages(r Release, base string) ([]string, string, error) {
	switch r.ID {
	case VLLM:
		for _, flavor := range []string{"rocm723", "rocm100"} {
			if strings.HasSuffix(r.Profile, "-"+flavor) {
				return []string{
					"--index",
					"https://wheels.vllm.ai/rocm/" + r.Version + "/" + flavor,
					"vllm==" + r.Version + "+" + flavor,
					"torchao==0.17.0",
				}, "vllm", nil
			}
		}
		return []string{"vllm==" + r.Version, "vllm-bnb-plugin==0.0.3", "nvidia-cuda-nvcc==13.0.*"}, "vllm", nil
	case SGLang:
		return []string{"sglang==" + r.Version, "nvidia-cuda-nvcc==13.0.*", "bitsandbytes"}, "sglang", nil
	case ExLlama:
		return []string{base + "[cu13]"}, "exllamav3", nil
	}
	return nil, "", errPackage
}

// Avoid inheriting credentials, config-file paths or interpreter injection
// settings into package installers and model server processes.
func Environment() []string {
	env := []string{}
	for _, pair := range os.Environ() {
		k, _, _ := strings.Cut(pair, "=")
		switch strings.ToUpper(k) {
		case "PATH",
			"HOME",
			"TMPDIR",
			"TEMP",
			"TMP",
			"SYSTEMROOT",
			"WINDIR",
			"COMSPEC",
			"PATHEXT",
			"LOCALAPPDATA",
			"APPDATA",
			"PROGRAMDATA",
			"PROGRAMFILES",
			"PROGRAMFILES(X86)",
			"USERPROFILE",
			"USERNAME",
			"USER",
			"LANG",
			"LC_ALL",
			"CUDA_HOME",
			"CUDA_PATH",
			"ROCM_PATH",
			"HIP_PATH",
			"LD_LIBRARY_PATH",
			"SYSTEMDRIVE",
			"NUMBER_OF_PROCESSORS",
			"SSL_CERT_FILE",
			"SSL_CERT_DIR",
			"XDG_RUNTIME_DIR",
			"XDG_CACHE_HOME",
			"HTTP_PROXY",
			"HTTPS_PROXY",
			"NO_PROXY":
			env = append(env, pair)
		}
	}
	return env
}
func (s Store) provision(ctx context.Context, r Release, dir string, log Progress) error {
	if r.pkg.url != "" {
		if e := r.pkg.install(ctx, dir, log); e != nil {
			return e
		}
	}
	if r.phonemes.url != "" {
		log("download", 0, r.phonemes.size, "安装本地 eSpeak NG 发音组件")
		if err := r.phonemes.install(ctx, dir, log); err != nil {
			return err
		}
		if speechLibraryDir(dir, r.System) == "" {
			return errPackage
		}
	}
	if r.Python == "" {
		if r.ID == Whisper {
			if e := buildWhisper(ctx, r, dir, log); e != nil {
				return e
			}
		}
		if r.ID == Whisper || r.ID == Audio {
			return verifyAudio(ctx, r, dir, log)
		}
		if r.ID == Strata {
			probe := exec.CommandContext(
				ctx,
				filepath.Join(dir, r.entry),
				"-EBs",
				filepath.Join(dir, r.script),
				"--version",
			)
			probe.Env = Environment()
			probe.Dir = dir
			if e := hostenv.RunInstaller(probe, func(line string) { log("verify", 0, 0, line) }); e != nil {
				return fmt.Errorf("Strata 版本检测失败（%w）", e)
			}
		}
		return ctx.Err()
	}
	uv, base := hostenv.UV(), dir
	var e error
	if r.WSL {
		uv, base, e = s.bootstrap(ctx, dir, log)
		if e != nil {
			return e
		}
	}
	if uv == "" {
		return errors.New("没有找到 uv，请先安装 Python 环境管理器 uv")
	}
	py := filepath.Join(base, r.entry)
	venv := filepath.Join(base, "runtime")
	if r.WSL {
		py = base + "/" + r.entry
		venv = base + "/runtime"
	}
	run := func(phase string, args ...string) error {
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		if r.WSL {
			cmd = wslCommand(ctx, s.Root, "bqtrain", args...)
		} else {
			cmd.Dir = dir
			cmd.Env = append(Environment(), "UV_NO_PROGRESS=1", "UV_NO_CONFIG=1", "UV_LINK_MODE=copy", "HF_HUB_OFFLINE=1", "DO_NOT_TRACK=1")
		}
		return hostenv.RunInstaller(cmd, func(line string) { log(phase, 0, 0, line) })
	}
	log("python", 0, 0, "创建独立 Python "+r.Python+" 环境")
	if e = run("python", uv, "--no-config", "--no-progress", "venv", "--python", r.Python, venv); e != nil {
		return fmt.Errorf("创建引擎运行时失败（%w）", e)
	}
	pkgs, module, e := corePackages(r, base)
	if e != nil {
		return e
	}
	args := []string{uv, "--no-config", "--no-progress", "pip", "install", "--link-mode", "copy", "--python", py}
	if e = run("install", append(args, pkgs...)...); e != nil {
		return fmt.Errorf("安装 %s 失败（%w）", r.Name, e)
	}
	if e = run("verify", py, "-IB", "-c", "import torch,"+module+";print(torch.__version__);assert torch.cuda.is_available(), 'GPU not available'"); e != nil {
		return fmt.Errorf("无法加载 %s 或访问 GPU，请检查驱动（%w）", r.Name, e)
	}
	if r.WSL {
		return hostenv.WritePrivate(filepath.Join(dir, "ready"), []byte(r.Profile))
	}
	return nil
}
