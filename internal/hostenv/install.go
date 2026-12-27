package hostenv

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func uv() string {
	if v, err := exec.LookPath("uv"); err == nil {
		return v
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{filepath.Join(home, ".local", "bin", "uv"), "/opt/homebrew/bin/uv", "/usr/local/bin/uv"} {
		if executable(p) {
			return p
		}
	}
	return ""
}
func CanInstall() bool { return uv() != "" }
func Install(ctx context.Context, root string, log func(string)) error {
	bin := uv()
	if bin == "" {
		return errors.New("没有找到 uv。请选择现有训练 Python，或安装 uv 后重试")
	}
	// A separate environment per attempt preserves the working one on interruption.
	if err := os.MkdirAll(filepath.Join(root, "envs"), 0700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Join(root, "envs"), "training-")
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			os.RemoveAll(dir)
		}
	}()
	py := venvPython(dir)
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = root
		return runInstaller(cmd, log)
	}
	log("正在创建隔离的 Python 3.13 环境")
	if err = run("venv", "--python", "3.13", dir); err != nil {
		return fmt.Errorf("创建虚拟环境失败: %w", err)
	}
	args := []string{
		"pip",
		"install",
		"--python",
		py,
		"datasets",
		"safetensors",
		"tokenizers",
		"sentencepiece",
		"tensorboard",
		"tensorboardX",
		"httpx",
		"torch",
		"torchvision",
		"gguf>=0.19",
		"einops",
		"accelerate",
		"peft",
		"diffusers",
		"pillow",
		"av",
		"ftfy",
		"soundfile",
		"scipy",
		"s3fs",
		"wandb",
		"sentence-transformers",
	}
	check := "import datasets, safetensors, transformers, torch, peft, trl, diffusers"
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		log("正在安装 MLX 和 Unsloth 核心训练库")
		args = append(
			args,
			"mlx==0.33.0",
			"mlx-lm==0.32.2",
			"torchao==0.18.0",
			"transformers>=5.7,<6",
			"trl",
			"unsloth>=2026.12.16",
			"unsloth_zoo>=2026.12.13",
		)
		check = "from unsloth import FastDecisionModel, DecisionTrainer; " + check + ", mlx_lm, mlx_lm.tuner, torchao"
	} else if _, err := exec.LookPath("nvidia-smi"); err == nil {
		log("正在安装 Unsloth 与 PyTorch 训练库")
		args = append(args, "unsloth", "unsloth_zoo", "transformers", "trl", "bitsandbytes")
		check = "import unsloth; " + check
	} else {
		log("正在安装 CPU 训练库")
		args = append(args, "transformers>=5.7,<6", "trl")
	}
	if err = run(args...); err != nil {
		return fmt.Errorf("安装训练库失败: %w", err)
	}
	// The core wheel also ships its own desktop application and a separate
	// web backend. Exclude them in this *new private* venv, before validation.
	// A user-provided interpreter is never changed.
	venv, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	packages := filepath.Join("lib", "python3.13", "site-packages")
	if runtime.GOOS == "windows" {
		packages = filepath.Join("Lib", "site-packages")
	}
	err = venv.RemoveAll(filepath.Join(packages, "studio"))
	venv.Close()
	if err != nil {
		return fmt.Errorf("清理训练库的附带应用失败: %w", err)
	}
	probe := exec.CommandContext(ctx, py, "-IB", "-c", check)
	probe.Dir = dir
	probe.Env = append(os.Environ(), "HF_HUB_OFFLINE=1", "UNSLOTH_DISABLE_STATISTICS=1")
	if out, e := probe.CombinedOutput(); e != nil {
		return fmt.Errorf("检查训练库失败: %s (%w)", SafeLine(string(out)), e)
	}
	if err = WritePrivate(filepath.Join(root, "envs", "active"), []byte(filepath.Base(dir))); err != nil {
		return err
	}
	done = true
	log("Python 运行时安装完成")
	return nil
}

func runInstaller(cmd *exec.Cmd, log func(string)) error {
	isolate(cmd)
	cmd.Cancel = func() error { killGroup(cmd); return nil }
	cmd.WaitDelay = 5 * time.Second
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err = cmd.Start(); err != nil {
		return err
	}
	scanner := bufio.NewScanner(pipe)
	scanner.Buffer(make([]byte, 65536), 2<<20)
	for scanner.Scan() {
		line := SafeLine(scanner.Text())
		if strings.Contains(line, "://") && strings.Contains(line, "@") {
			line = "[已隐藏下载地址]"
		}
		if line != "" {
			log(line)
		}
	}
	if err = scanner.Err(); err != nil {
		killGroup(cmd)
		_ = cmd.Wait()
		return err
	}
	return cmd.Wait()
}
