package isolate

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type Options struct {
	MemoryMiB       int  `json:"memoryMiB"`
	FileMiB         int  `json:"fileMiB"`
	Seconds         int  `json:"seconds"`
	WindowsFallback bool `json:"windowsFallback"`
}

func Default() Options { return Options{MemoryMiB: 2048, FileMiB: 64, Seconds: 90} }
func (o Options) Check() error {
	if o.FileMiB < 1 || o.FileMiB > 4096 || o.MemoryMiB < 256 || o.MemoryMiB > 131072 || o.Seconds < 1 ||
		o.Seconds > 600 ||
		o.WindowsFallback && runtime.GOOS != "windows" {
		return errors.New("沙盒设置超出范围。内存为 256 到 131072 MiB，文件大小为 1 到 4096 MiB，超时为 1 到 600 秒")
	}
	return nil
}

type Program struct {
	Root      string
	Directory string
	Tool      string
	Content   string
	Options   Options
	Host      bool `json:"-"`
}

func Run(parent context.Context, p Program, output io.Writer) error {
	if p.Host && os.Getenv("BQTRAIN_HOST_TOOLS") != "1" {
		return errors.New("当前服务未开放主机命令")
	}
	if err := p.Options.Check(); err != nil {
		return err
	}
	if p.Content == "" || len(p.Content) > 65536 || strings.ContainsRune(p.Content, 0) ||
		p.Tool != "python" && p.Tool != "terminal" {
		return errors.New("无效的沙盒工具或参数")
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(p.Options.Seconds)*time.Second)
	defer cancel()
	path, e := filepath.EvalSymlinks(p.Directory)
	if e != nil || !filepath.IsAbs(path) || path == filepath.Dir(path) {
		return errors.New("对话工作目录不可用")
	}
	p.Directory = path
	cmd, begin, finish, e := p.prepare(ctx)
	if e != nil {
		return e
	}
	defer finish()
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdout, cmd.Stderr = output, output
	if e = cmd.Start(); e != nil {
		return e
	}
	done := make(chan error, 1)
	if e = begin(); e != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return e
	}
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case e := <-done:
			if cmd.Cancel != nil {
				_ = cmd.Cancel()
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return e
		case <-ctx.Done():
			<-done
			return ctx.Err()
		case <-ticker.C:
			if e = checkLimits(ctx, cmd, p); e != nil {
				cancel()
				<-done
				return e
			}
		}
	}
}

type Probe struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Detail    string `json:"detail"`
}

func ProbeTool(ctx context.Context, root, name string, opts Options) Probe {
	result := Probe{Name: name}
	dir, e := os.MkdirTemp(root, ".sandbox-probe-")
	if e != nil {
		result.Detail = "无法创建独立检测目录"
		return result
	}
	defer os.RemoveAll(dir)
	payload := "echo bq-ready"
	if name == "python" {
		payload = "print('bq-ready')"
	}
	var out strings.Builder
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	err := Run(ctx, Program{Root: root, Directory: dir, Tool: name, Content: payload, Options: opts}, &out)
	result.Available = err == nil && strings.Contains(out.String(), "bq-ready")
	if !result.Available {
		result.Detail = "检测命令未返回预期结果"
		if err != nil {
			result.Detail = err.Error()
		}
	}
	return result
}
func Backend() string {
	switch runtime.GOOS {
	case "darwin":
		return "macOS Seatbelt"
	case "linux":
		return "Linux bubblewrap"
	case "windows":
		return "Microsoft MXC " + MXCVersion
	}
	return ""
}
