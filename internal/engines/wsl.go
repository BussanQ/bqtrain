package engines

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"bqtrain/internal/hostenv"
)

// Each Windows workspace uses its own distribution and an unprivileged
// account. Never select the user's default distribution or shell profile.
func distro(root string) string {
	h := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(root))))
	return fmt.Sprintf("BQTrain-%x", h[:6])
}
func wslDirectory(root, dir string) string {
	return "/home/bqtrain/engines/" + distro(root) + "/" + dir
}
func wslBinary() string {
	return filepath.Join(os.Getenv("SystemRoot"), "System32", "wsl.exe")
}
func WSLPath(name string) (string, error) {
	if len(name) < 3 || name[1] != ':' || !(name[2] == '\\' || name[2] == '/') ||
		!((name[0] >= 'A' && name[0] <= 'Z') || (name[0] >= 'a' && name[0] <= 'z')) ||
		strings.ContainsAny(name[2:], ":\x00\r\n") {
		return "", errors.New("WSL2 需要 Windows 本机盘符路径")
	}
	for _, p := range strings.FieldsFunc(name[3:], func(r rune) bool { return r == '/' || r == '\\' }) {
		if p == ".." || p == "." {
			return "", errPackage
		}
	}
	return "/mnt/" + strings.ToLower(name[:1]) + strings.ReplaceAll(name[2:], "\\", "/"), nil
}
func wslCommand(ctx context.Context, root, user string, args ...string) *exec.Cmd {
	initial := []string{"--distribution", distro(root), "--user", user, "--cd", "/", "--exec"}
	cmd := exec.CommandContext(ctx, wslBinary(), append(initial, args...)...)
	cmd.Env = append(os.Environ(), "WSL_UTF8=1")
	return cmd
}
func (s Store) wslMarker() string { return filepath.Join(s.Root, "engines", "managed", "wsl") }
func (s Store) WSLReady() bool {
	if runtime.GOOS != "windows" {
		return false
	}
	raw, e := os.ReadFile(s.wslMarker())
	return e == nil && string(raw) == distro(s.Root)
}
func (s Store) SetupWSL(ctx context.Context, log Progress) error {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		return errors.New("WSL2 仅适用于 Windows x64")
	}
	if s.WSLReady() {
		return nil
	}
	marker := s.wslMarker()
	if e := os.MkdirAll(filepath.Dir(marker), 0700); e != nil {
		return e
	}
	name := distro(s.Root)
	run := func(cmd *exec.Cmd) error {
		return hostenv.RunInstaller(cmd, func(line string) { log("wsl", 0, 0, strings.ReplaceAll(line, "\x00", "")) })
	}
	// Check that the name is not already in use before recording ownership.
	if raw, e := os.ReadFile(marker + ".pending"); e != nil || string(raw) != name {
		list := exec.CommandContext(ctx, wslBinary(), "--list", "--quiet")
		list.Env = append(os.Environ(), "WSL_UTF8=1")
		output, e := list.Output()
		if e == nil &&
			strings.Contains(strings.ToLower(strings.ReplaceAll(string(output), "\x00", "")), strings.ToLower(name)) {
			return errors.New("同名 WSL 发行版已存在，不能接管，请检查工作区路径")
		}
		log("wsl", 0, 0, "正在安装专用 Ubuntu 24.04。Windows 可能要求系统确认和重启")
		setup := exec.CommandContext(
			ctx,
			wslBinary(),
			"--install",
			"Ubuntu-24.04",
			"--name",
			name,
			"--no-launch",
			"--version",
			"2",
		)
		setup.Env = append(os.Environ(), "WSL_UTF8=1")
		if e = run(setup); e != nil {
			return fmt.Errorf("无法安装专用 WSL2，请检查 WSL 版本和虚拟化设置，按系统提示重启后重试（%w）", e)
		}
		if e = hostenv.WritePrivate(marker+".pending", []byte(name)); e != nil {
			return e
		}
	}
	if e := run(wslCommand(ctx, s.Root, "root", "/usr/bin/id", "-u", "bqtrain")); e != nil {
		if e = run(wslCommand(ctx, s.Root, "root", "/usr/sbin/useradd", "-m", "-s", "/bin/bash", "bqtrain")); e != nil {
			return e
		}
	}
	if e := run(wslCommand(ctx, s.Root, "bqtrain", "/usr/bin/test", "-w", "/home/bqtrain")); e != nil {
		return e
	}
	if e := hostenv.WritePrivate(marker, []byte(name)); e != nil {
		return e
	}
	_ = os.Remove(marker + ".pending")
	return nil
}
func removeWSL(root, generation string) error {
	if runtime.GOOS != "windows" || !generationRE.MatchString(generation) {
		return errPackage
	}
	if !(Store{Root: root}).WSLReady() {
		return errors.New("请先完成 WSL 初始化")
	}
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	return wslCommand(ctx, root, "bqtrain", "/usr/bin/rm", "-rf", "--", wslDirectory(root, generation)).Run()
}

var linuxUV = archive{
	"https://files.pythonhosted.org/packages/82/2e/71128f4d8235d7d82560f0c9ab305f26880a2122e4402f464dff7aae14f1/uv-0.14.0-py3-none-manylinux2014_x86_64.manylinux_2_17_x86_64.whl",
	"db600d1278ae358b79cad74f956e1e147a9d234303dbf67c2749bb9f0446bb66",
	"",
	17846710,
}

func (s Store) bootstrap(ctx context.Context, dir string, log Progress) (string, string, error) {
	if !s.WSLReady() {
		return "", "", errors.New("请先设置专用 WSL2 环境")
	}
	linux := wslDirectory(s.Root, filepath.Base(dir))
	temp, e := os.MkdirTemp(dir, "uv-")
	if e != nil {
		return "", "", e
	}
	defer os.RemoveAll(temp)
	if e = linuxUV.install(ctx, temp, log); e != nil {
		return "", "", e
	}
	binary, e := WSLPath(filepath.Join(temp, "uv-0.14.0.data", "scripts", "uv"))
	if e != nil {
		return "", "", e
	}
	if e = hostenv.RunInstaller(wslCommand(ctx, s.Root, "bqtrain", "/usr/bin/install", "-D", "-m", "0700", "--", binary, linux+"/uv"), func(line string) { log("wsl", 0, 0, line) }); e != nil {
		return "", "", e
	}
	return linux + "/uv", linux, nil
}

// WSLServer sets a separate Linux process group in the private distribution.
// Cancelling only the Windows wsl.exe proxy can otherwise leave GPU workers.
func WSLServer(ctx context.Context, root string, rt Runtime, id string, env, args []string) (*exec.Cmd, func(), error) {
	if !rt.WSL || !strings.HasPrefix(rt.Directory, "/home/bqtrain/engines/"+distro(root)+"/install-") ||
		!regexp.MustCompile(`^[a-f0-9]{48}$`).MatchString(id) {
		return nil, nil, errPackage
	}
	pid := rt.Directory + "/server-" + id + ".pid"
	argv := []string{
		"/usr/bin/setsid",
		"--wait",
		"/bin/sh",
		"-c",
		`umask 077; echo "$$" > "$1" || exit 1; shift; exec "$@"`,
		"bqtrain",
		pid,
		"/usr/bin/env",
		"-i",
		"HOME=/home/bqtrain",
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"LANG=C.UTF-8",
		"LD_LIBRARY_PATH=/usr/lib/wsl/lib:/opt/rocm/lib",
	}
	argv = append(argv, env...)
	argv = append(argv, rt.Executable)
	argv = append(argv, args...)
	cmd := wslCommand(ctx, root, "bqtrain", argv...)
	hostenv.IsolateProcess(cmd)
	cleanup := sync.OnceFunc(func() {
		stop, done := context.WithTimeout(context.Background(), 12*time.Second)
		defer done()
		_ = wslCommand(
			stop,
			root,
			"bqtrain",
			"/bin/sh",
			"-c",
			`if [ -f "$1" ]; then p=$(cat "$1"); case "$p" in ''|*[!0-9]*|0|1) exit 1;; esac; /bin/kill -KILL -- "-$p"; rm -f -- "$1"; fi`,
			"bqtrain",
			pid,
		).Run()
	})
	cancel := cmd.Cancel
	cmd.Cancel = func() error { cleanup(); return cancel() }
	return cmd, cleanup, nil
}
