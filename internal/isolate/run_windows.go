package isolate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func attachJob(job windows.Handle, pid uint32) error {
	proc, e := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(proc)
	if e = windows.AssignProcessToJobObject(job, proc); e != nil {
		return e
	}
	snapshot, e := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for e = windows.Thread32First(snapshot, &entry); e == nil; e = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		h, e := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if e != nil {
			return e
		}
		_, e = windows.ResumeThread(h)
		windows.CloseHandle(h)
		return e
	}
	return errors.New("无法启动受限沙盒执行器")
}

func (p Program) prepare(ctx context.Context) (*exec.Cmd, func() error, func(), error) {
	var executor string
	var e error
	if !p.Host {
		executor, e = CheckMXC(p.Root)
		if e != nil {
			return nil, nil, nil, e
		}
	}
	win, e := windows.GetWindowsDirectory()
	if e != nil {
		return nil, nil, nil, e
	}
	system, e := windows.GetSystemDirectory()
	if e != nil {
		return nil, nil, nil, e
	}
	dir, e := os.MkdirTemp(p.Root, ".executor-")
	if e != nil {
		return nil, nil, nil, e
	}
	clean := true
	defer func() {
		if clean {
			_ = os.RemoveAll(dir)
		}
	}()
	payload := "tool.cmd"
	src := "@echo off\r\nchcp 65001 >nul\r\n" + p.Content + "\r\n"
	cli := filepath.Join(system, "cmd.exe")
	interpreter := cli
	env := []string{
		"SystemRoot=" + win,
		"WINDIR=" + win,
		"ComSpec=" + cli,
		"TMP=" + p.Directory,
		"TEMP=" + p.Directory,
		"USERPROFILE=" + p.Directory,
		"PATH=" + system,
	}
	readonly := []string{win, dir}
	// The tool text goes only into a read-only script. MXC starts the system
	// command interpreter or a configured Python, never a command from PATH.
	line := windows.ComposeCommandLine([]string{cli}) + ` /d /s /q /c ""` + filepath.Join(dir, payload) + `""`
	if p.Tool == "python" {
		python := os.Getenv("BQTRAIN_SANDBOX_PYTHON")
		if python == "" {
			python, e = exec.LookPath("python.exe")
		}
		if e != nil || !filepath.IsAbs(python) || strings.Contains(strings.ToLower(python), "\\windowsapps\\") {
			return nil, nil, nil, errors.New("请安装独立 Python 或设置 BQTRAIN_SANDBOX_PYTHON")
		}
		python, e = filepath.EvalSymlinks(python)
		if e != nil || filepath.Dir(filepath.Dir(python)) == filepath.Dir(python) {
			return nil, nil, nil, errors.New("无效的 Python 安装路径")
		}
		interpreter = python
		payload = "tool.py"
		src = p.Content
		readonly = append(readonly, filepath.Dir(python))
		line = windows.ComposeCommandLine([]string{python, "-IB", "-X", "utf8", filepath.Join(dir, payload)})
	}
	if e = os.WriteFile(filepath.Join(dir, payload), []byte(src), 0600); e != nil {
		return nil, nil, nil, e
	}
	var cmd *exec.Cmd
	if p.Host {
		cmd = exec.CommandContext(ctx, interpreter)
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
		cmd.Dir = p.Directory
		cmd.Env = env
	} else {
		id := make([]byte, 12)
		if _, e = rand.Read(id); e != nil {
			return nil, nil, nil, e
		}
		raw, e := mxcRequest(hex.EncodeToString(id), p.Directory, line, env, readonly, p.Options)
		if e != nil {
			return nil, nil, nil, e
		}
		cfg := filepath.Join(dir, "request.json")
		if e = os.WriteFile(cfg, raw, 0600); e != nil {
			return nil, nil, nil, e
		}
		cmd = exec.CommandContext(ctx, executor, cfg)
		cmd.SysProcAttr = &syscall.SysProcAttr{}
		cmd.Dir = filepath.Dir(executor)
	}
	job, e := windows.CreateJobObject(nil, nil)
	if e != nil {
		return nil, nil, nil, e
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_JOB_MEMORY | windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS
	limits.BasicLimitInformation.ActiveProcessLimit = 64
	limits.JobMemoryLimit = uintptr(p.Options.MemoryMiB) << 20
	if _, e = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); e != nil {
		windows.CloseHandle(job)
		return nil, nil, nil, e
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags = windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP
	cmd.Cancel = func() error { return windows.TerminateJobObject(job, 1) }
	clean = false
	return cmd, func() error { return attachJob(job, uint32(cmd.Process.Pid)) }, func() { windows.CloseHandle(job); _ = os.RemoveAll(dir) }, nil
}

func checkLimits(ctx context.Context, cmd *exec.Cmd, p Program) error {
	// Windows Job Objects cap memory and process counts, not individual files.
	// Scan the scratch folder while a job is running without traversing links.
	files := 0
	return filepath.WalkDir(p.Directory, func(_ string, entry fs.DirEntry, e error) error {
		if e != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		files++
		if files > 65536 {
			return errors.New("对话目录中的文件过多")
		}
		if entry.Type().IsRegular() {
			if st, e := entry.Info(); e == nil && st.Size() > int64(p.Options.FileMiB)<<20 {
				return errors.New("对话文件超过沙盒大小限制")
			}
		}
		return nil
	})
}
