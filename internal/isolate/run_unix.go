//go:build !windows

package isolate

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strconv"
	"syscall"

	"github.com/shirou/gopsutil/v4/process"
)

const seatbelt = `(version 1)
 (deny default)
 (import "dyld-support.sb")
 (allow file-map-executable (subpath "/System/Library") (subpath "/usr/lib") (subpath "/Library/Developer/CommandLineTools"))
 (allow process-exec process-fork sysctl-read file-read-metadata)
 (allow file-read* (subpath "/bin") (subpath "/usr/bin") (subpath "/usr/lib") (subpath "/usr/share") (subpath "/System/Library") (subpath "/Library/Developer/CommandLineTools") (literal "/dev/urandom") (literal "/dev/random") (literal "/dev/null"))
 (allow file-write-data (literal "/dev/null"))
 (allow file-read* file-write* (subpath (param "SCRATCH")))`

func (p Program) prepare(ctx context.Context) (*exec.Cmd, func() error, func(), error) {
	path := p.Directory
	call := []string{"/bin/sh", "-c", p.Content}
	if p.Tool == "python" {
		python := "/usr/bin/python3"
		if runtime.GOOS == "darwin" {
			python = "/Library/Developer/CommandLineTools/usr/bin/python3"
		}
		call = []string{python, "-IB", "-c", p.Content}
	}
	// Apply hard file size, CPU and descriptor limits inside the sandbox.
	// Program text is a separate argument, never part of the wrapper script.
	limit := []string{
		"/bin/sh",
		"-c",
		`ulimit -f "$1" && ulimit -t "$2" && ulimit -n 256 && shift 2 && exec "$@"`,
		"bq",
		strconv.Itoa(p.Options.FileMiB * 1024),
		strconv.Itoa(p.Options.Seconds),
	}
	call = append(limit, call...)
	var cmd *exec.Cmd
	if p.Host {
		// Explicit one-turn host access retains a clean environment, the chat
		// working directory, hard limits, process-group cancellation and timeout.
		cmd = exec.CommandContext(ctx, call[0], call[1:]...)
	} else {
		switch runtime.GOOS {
		case "darwin":
			cmd = exec.CommandContext(ctx, "/usr/bin/sandbox-exec", append([]string{"-D", "SCRATCH=" + path, "-p", seatbelt}, call...)...)
		case "linux":
			bwrap, e := exec.LookPath("bwrap")
			if e != nil {
				return nil, nil, nil, errors.New("代码工具需要安装 bubblewrap")
			}
			// prlimit measures bytes uniformly across dash, bash and busybox.
			args := []string{"--unshare-all", "--die-with-parent", "--new-session", "--cap-drop", "ALL",
				"--ro-bind", "/usr", "/usr", "--symlink", "usr/bin", "/bin", "--symlink", "usr/lib", "/lib",
				"--symlink", "usr/lib64", "/lib64", "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp",
				"--bind", path, "/work", "--chdir", "/work", "--setenv", "HOME", "/work", "--setenv", "TMPDIR", "/tmp",
				"--", "/usr/bin/prlimit", "--as=" + strconv.FormatInt(int64(p.Options.MemoryMiB)<<20, 10), "--fsize=" + strconv.FormatInt(int64(p.Options.FileMiB)<<20, 10),
				"--cpu=" + strconv.Itoa(p.Options.Seconds), "--nofile=256", "--"}
			cmd = exec.CommandContext(ctx, bwrap, append(args, call[len(limit):]...)...)
		default:
			return nil, nil, nil, errors.New("当前平台没有可用的系统沙盒")
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Dir = path
	cmd.Env = []string{"HOME=" + path, "TMPDIR=" + path, "PATH=/usr/bin:/bin", "LANG=en_US.UTF-8"}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd, func() error { return nil }, func() {}, nil
}

func checkLimits(ctx context.Context, cmd *exec.Cmd, p Program) error {
	// Darwin does not reliably implement RLIMIT_AS. Monitor resident memory
	// across the command and its descendants. This is a sampled limit.
	root, e := process.NewProcessWithContext(ctx, int32(cmd.Process.Pid))
	if e != nil {
		return nil
	}
	queue := []*process.Process{root}
	total := uint64(0)
	for i := 0; i < len(queue); i++ {
		if len(queue) > 64 {
			return errors.New("沙盒进程数量超过上限")
		}
		proc := queue[i]
		if mem, e := proc.MemoryInfoWithContext(ctx); e == nil {
			total += mem.RSS
		}
		if total > uint64(p.Options.MemoryMiB)<<20 {
			return errors.New("沙盒占用的内存超过上限")
		}
		if children, e := proc.ChildrenWithContext(ctx); e == nil {
			queue = append(queue, children...)
		}
	}
	return nil
}
