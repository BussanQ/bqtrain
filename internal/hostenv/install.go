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

// UV returns the absolute location of the user's installer.
func UV() string {
	file := uv()
	if file == "" {
		return ""
	}
	full, e := filepath.Abs(file)
	if e != nil {
		return ""
	}
	return full
}

// IsolateProcess lets cancellation stop a worker's entire process tree.
func IsolateProcess(cmd *exec.Cmd) {
	isolate(cmd)
	cmd.Cancel = func() error { killGroup(cmd); return nil }
	cmd.WaitDelay = 5 * time.Second
}

// RunInstaller only records sanitized installer output.
func RunInstaller(cmd *exec.Cmd, log func(string)) error {
	return runInstaller(cmd, log)
}
func Install(ctx context.Context, root string, log func(string)) error {
	return InstallTraining(ctx, root, "auto", log)
}
func InstallTraining(ctx context.Context, root, flavor string, log func(string)) error {
	return InstallAndSelect(ctx, root, flavor, log, nil)
}

// InstallAndSelect builds and validates a new private environment without
// mutating an existing one. Save the explicit selection before publishing
// the optional auto-discovery pointer. A failed selection is rolled back
// together with the candidate directory.
func InstallAndSelect(
	ctx context.Context,
	root, flavor string,
	log func(string),
	selectPython func(string, string) error,
) error {
	backend, err := ResolveTrainingFlavor(flavor)
	if err != nil {
		return err
	}
	bin := UV()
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
		cmd := exec.CommandContext(ctx, bin, append([]string{"--no-config", "--no-progress"}, args...)...)
		cmd.Dir = root
		return runInstaller(cmd, log)
	}
	log("正在创建隔离的 Python 3.13 环境")
	if err = run("venv", "--python", "3.13", dir); err != nil {
		return fmt.Errorf("创建虚拟环境失败: %w", err)
	}
	pkgs, only, check := trainingPackages(backend, runtime.GOOS)
	log("正在安装训练库 · " + backend)
	args := []string{"pip", "install", "--python", py}
	if err = run(append(args, pkgs...)...); err != nil {
		return fmt.Errorf("安装 %s 训练库失败（%w）", backend, err)
	}
	if len(only) > 0 {
		if err = run(append(append(args, "--no-deps"), only...)...); err != nil {
			return fmt.Errorf("安装 Unsloth 计算库失败（%w）", err)
		}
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
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = WritePrivate(filepath.Join(dir, "bqtraining"), []byte(backend)); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if selectPython != nil {
		if err = selectPython(py, backend); err != nil {
			return err
		}
		// The service configuration now references this interpreter. Never
		// remove it on a failed marker update or late cancellation.
		done = true
	}
	if err = WritePrivate(filepath.Join(root, "envs", "active"), []byte(filepath.Base(dir))); err != nil {
		if !done {
			return err
		}
		log("已保存解释器选择，但无法更新自动发现记录")
	}
	done = true
	log("Python 运行时安装完成")
	return nil
}

func runInstaller(cmd *exec.Cmd, log func(string)) error {
	IsolateProcess(cmd)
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
