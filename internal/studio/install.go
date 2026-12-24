package studio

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
		return errors.New("没有找到 uv。请选择现有 Studio Python，或安装 uv 后重试")
	}
	// A separate environment per attempt preserves the working one on interruption.
	if err := os.MkdirAll(filepath.Join(root, "envs"), 0700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Join(root, "envs"), "studio-")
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
	// Read dependency policy from the exact Studio wheel we are about to run.
	// On Apple Silicon an unqualified mlx-lm install otherwise resolves a
	// Transformers version incompatible with Studio's tokenizer.
	const release = "2026.12.15"
	log("正在准备 Unsloth Studio " + release)
	if err = run("pip", "install", "--python", py, "--no-deps", "unsloth=="+release); err != nil {
		return fmt.Errorf("下载 Studio 失败: %w", err)
	}
	paths, err := exec.CommandContext(ctx, py, "-I", "-c", "import sysconfig; print(sysconfig.get_path('purelib'))").Output()
	if err != nil {
		return fmt.Errorf("定位 Python 包失败: %w", err)
	}
	req := func(p string) string {
		return filepath.Join(strings.TrimSpace(string(paths)), "studio", "backend", "requirements", p)
	}
	single := func(p string) string { return req(filepath.Join("single-env", p)) }
	args := []string{"pip", "install", "--python", py, "unsloth[studio]==" + release,
		"-c", single("constraints.txt"), "-r", req("studio.txt"), "-r", req("extras.txt"),
		"-r", req("diffusers-pin.txt"), "-r", single("data-designer-deps.txt")}
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		args = append(args, "--overrides", single("overrides-darwin-arm64.txt"),
			"mlx==0.33.0", "mlx-lm==0.32.2", "mlx-vlm==0.8.6", "mlx-audio==0.6.5",
			"torch==2.11.0", "torchvision==0.26.0", "torchaudio==2.11.0",
			"transformers==5.5.4", "peft==0.18.1", "trl==0.23.1")
	}
	log("正在安装 Studio 与训练依赖")
	if err = run(args...); err != nil {
		return fmt.Errorf("安装依赖失败: %w", err)
	}
	log("正在安装配方、音频和图像组件")
	if err = run("pip", "install", "--python", py, "--no-deps", "-r", req("extras-no-deps.txt"), "-r", single("data-designer.txt")); err != nil {
		return fmt.Errorf("安装扩展组件失败: %w", err)
	}
	if out, e := exec.CommandContext(ctx, py, "-I", "-c", "import studio.backend, uvicorn, fastapi, torch, transformers, tokenizers, multipart").CombinedOutput(); e != nil {
		return fmt.Errorf("检查 Studio 依赖失败: %s (%w)", SafeLine(string(out)), e)
	}
	// Verify the actual app startup before marking this environment active.
	testDir, err := os.MkdirTemp(root, "check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(testDir)
	log("正在验证本地服务")
	if err = verifyInstall(ctx, testDir, py, log); err != nil {
		return fmt.Errorf("Studio 服务验证失败: %w", err)
	}
	if err = WritePrivate(filepath.Join(root, "envs", "active"), []byte(filepath.Base(dir))); err != nil {
		return err
	}
	done = true
	log("Python 运行时安装完成")
	return nil
}

func verifyInstall(ctx context.Context, root, py string, log func(string)) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	proc, pwd, err := Launch(root, Config{Python: py}, log)
	if err != nil {
		return err
	}
	defer proc.Stop()
	origin, err := proc.WaitReady(ctx)
	if err != nil {
		return err
	}
	c, err := NewClient(origin)
	if err != nil {
		return err
	}
	defer c.Close()
	if err = c.Login(ctx, "unsloth", pwd); err != nil {
		return err
	}
	var health map[string]any
	return c.Get(ctx, "/api/health", &health)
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
