package studio

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func llamaBinary() string {
	if runtime.GOOS == "windows" {
		return "llama-server.exe"
	}
	return "llama-server"
}

// Use the same resolver for the child environment and the desktop status.
func LlamaDir(root string, c Config) (string, string) {
	private := filepath.Join(root, "llama.cpp")
	if c.LlamaDir != "" && filepath.Clean(c.LlamaDir) != private {
		return c.LlamaDir, "selected"
	}
	if executable(filepath.Join(private, llamaBinary())) {
		return private, "private"
	}
	shared := filepath.Join(defaultBase(), "llama.cpp")
	if executable(filepath.Join(shared, llamaBinary())) {
		return shared, "shared"
	}
	return "", ""
}

func CanInstallLlama(root string) bool {
	_, err := os.Lstat(filepath.Join(root, "llama.cpp"))
	return os.IsNotExist(err)
}

// Invoke only the installer shipped with the selected Studio package. No shell,
// user-provided download URL or write into a discovered system installation.
func InstallLlama(ctx context.Context, root string, cfg Config, log func(string)) error {
	python := interpreter(root, cfg)
	if python == "" {
		return errors.New("需要先选择或安装 Studio Python 运行时")
	}
	if !CanInstallLlama(root) {
		return errors.New("独立 llama.cpp 目录已存在，请在模型库管理引擎或选择其他目录")
	}
	tmp, err := os.MkdirTemp(root, ".llama-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	stage := filepath.Join(tmp, "llama.cpp")
	run := func(action string) error {
		cmd := exec.CommandContext(ctx, python, "-I", "-B", "-u", "-m", "studio.install_llama_prebuilt", action, stage)
		cmd.Dir = tmp
		cmd.Env = environment(root, python, Config{LlamaDir: stage})
		return runInstaller(cmd, log)
	}
	log("正在选择适用本机的 llama.cpp 预编译版本")
	if err = run("--install-dir"); err != nil {
		return fmt.Errorf("安装 llama.cpp 失败，请查看运行日志或手动指定已有目录 (%w)", err)
	}
	if !executable(filepath.Join(stage, llamaBinary())) {
		return errors.New("下载的 llama.cpp 缺少可执行的 llama-server")
	}
	log("正在校验 llama.cpp 安装")
	if err = run("--check-installed"); err != nil {
		return fmt.Errorf("llama.cpp 校验失败 (%w)", err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if !CanInstallLlama(root) {
		return errors.New("目标目录在下载期间已变化，已取消启用")
	}
	if err = os.Rename(stage, filepath.Join(root, "llama.cpp")); err != nil {
		return err
	}
	log("已启用 BQTrain 独立 llama.cpp")
	return nil
}
