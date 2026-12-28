package agentcli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

type StartModel func(context.Context, Options) (Target, func(), error)
type Runner struct {
	StateRoot string
	Binary    string
	Start     StartModel
	In        io.Reader
	Out, Err  io.Writer
}

func List(output io.Writer) error {
	for _, c := range Clients {
		status := "未检测到"
		if full := c.Executable(); full != "" {
			status = full
		}
		if _, e := fmt.Fprintf(output, "%-13s %-24s %s\n", c.Key, c.Name, status); e != nil {
			return e
		}
	}
	return nil
}

func (r Runner) Run(ctx context.Context, argv []string) error {
	o, e := Parse(argv)
	if e != nil {
		return e
	}
	c, _ := Find(o.Agent)
	if !o.Serve && o.Endpoint == "" {
		o.Endpoint = os.Getenv("BQTRAIN_BASE_URL")
		if o.Endpoint == "" {
			o.Endpoint = "http://127.0.0.1:8110/v1"
		}
	}
	if o.APIKey == "" {
		o.APIKey = os.Getenv("BQTRAIN_API_KEY")
	}
	if e = o.Validate(); e != nil {
		return e
	}
	if o.Preview {
		p, e := o.PreviewProfile()
		if e != nil {
			return e
		}
		report := object{
			"launch":            false,
			"client":            c.Name,
			"model":             o.Model,
			"configured_server": o.Endpoint,
			"serve":             o.Serve,
			"persist":           o.Persist,
			"subagent":          o.Delegate,
			"profile":           p,
		}
		enc := json.NewEncoder(r.Out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	exe := c.Executable()
	if exe == "" && !o.Check {
		return fmt.Errorf("没有找到 %s，请安装并检查 PATH", c.Command)
	}
	if o.Check {
		fmt.Fprintf(r.Out, "%s  %s\n", c.Name, exe)
		if o.Serve {
			if filepath.IsAbs(o.Model) {
				if _, e := os.Stat(o.Model); e != nil {
					return errors.New("找不到本机模型")
				}
			}
			if exe == "" {
				return errors.New("未检测到客户端命令")
			}
			fmt.Fprintln(r.Out, "加载选项有效，未启动推理进程")
			return nil
		}
	}
	var target Target
	if o.Serve {
		if r.Start == nil {
			return errors.New("缺少本地模型启动器")
		}
		var closeModel func()
		target, closeModel, e = r.Start(ctx, o)
		if e != nil {
			return e
		}
		defer closeModel()
	} else {
		target, e = resolve(ctx, o)
		if e != nil {
			return e
		}
	}
	if o.Check {
		fmt.Fprintf(r.Out, "已连接模型 %s，上下文 %d\n", target.Model, target.Context)
		if exe == "" {
			return errors.New("未检测到客户端命令")
		}
		return nil
	}
	if target.Context > 0 {
		if o.Context > target.Context && !o.Serve {
			return errors.New("请求的上下文超过已加载模型的窗口")
		}
		if o.Context == 0 || o.Context > target.Context {
			o.Context = target.Context
		}
	}
	o.Model = target.Model
	if o.Context > 0 && o.Output >= o.Context {
		return errors.New("输出上限不能超过上下文窗口")
	}
	endpoint, token, stop, e := startGateway(ctx, target, o)
	if e != nil {
		return e
	}
	defer stop()
	var home string
	if o.Persist {
		if !filepath.IsAbs(r.StateRoot) {
			return errors.New("持久化目录未设置")
		}
		fingerprint := sha256.Sum256([]byte(target.Base + "\x00" + target.Model))
		if o.Serve {
			fingerprint = sha256.Sum256([]byte(o.Agent + "\x00" + target.Model))
		}
		home = filepath.Join(r.StateRoot, "clients", c.Key, fmt.Sprintf("%x", fingerprint[:12]))
		if e = os.MkdirAll(home, 0700); e != nil {
			return e
		}
	} else {
		home, e = os.MkdirTemp("", "bqtrain-client-*")
		if e != nil {
			return e
		}
		defer os.RemoveAll(home)
	}
	profile, e := o.Profile(home, r.Binary, endpoint, token)
	if e != nil {
		return e
	}
	cleanup, e := materialize(home, profile)
	if e != nil {
		return e
	}
	defer cleanup()
	cmd, e := clientCommand(ctx, exe, profile.Args)
	if e != nil {
		return e
	}
	cmd.Env = profile.environment(os.Environ())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = r.In, r.Out, r.Err
	cmd.WaitDelay = 4 * time.Second
	if e = cmd.Run(); e != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if x, ok := e.(*exec.ExitError); ok {
			return fmt.Errorf("%s 已退出，状态码 %d", c.Name, x.ExitCode())
		}
		return fmt.Errorf("%s 启动失败，请检查命令的执行权限", c.Name)
	}
	return nil
}

func clientCommand(ctx context.Context, exe string, args []string) (*exec.Cmd, error) {
	if runtime.GOOS == "windows" && slices.Contains([]string{".bat", ".cmd"}, strings.ToLower(filepath.Ext(exe))) {
		// Windows shims need cmd.exe. Keep every word quoted and reject
		// shell expansions even for intentionally supplied passthrough args.
		command := []string{}
		for _, arg := range append([]string{exe}, args...) {
			if strings.ContainsAny(arg, "\n\r\"%!&|<>^") {
				return nil, errors.New("批处理启动器无法传递此参数，请使用原生可执行文件")
			}
			command = append(command, "\""+arg+"\"")
		}
		shell := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
		if !filepath.IsAbs(shell) {
			return nil, errors.New("无法定位系统命令解释器")
		}
		return windowsClient(ctx, shell, strings.Join(command, " ")), nil
	}
	return exec.CommandContext(ctx, exe, args...), nil
}

func (p Profile) environment(old []string) []string {
	env := []string{}
	remove := map[string]bool{}
	for k := range p.Environment {
		remove[strings.ToUpper(k)] = true
	}
	for _, k := range p.Remove {
		remove[strings.ToUpper(k)] = true
	}
	for _, entry := range old {
		key, _, _ := strings.Cut(entry, "=")
		if !remove[strings.ToUpper(key)] {
			env = append(env, entry)
		}
	}
	for k, v := range p.Environment {
		env = append(env, k+"="+v)
	}
	return env
}

// Generated files contain session-only credentials. Even for --persist,
// preserve client state separately, and remove generated config on exit.
// Refuse to replace a file that already belongs to the user.
func materialize(home string, p Profile) (func(), error) {
	dir, e := os.OpenRoot(home)
	if e != nil {
		return nil, e
	}
	generated := map[string]string{}
	cleanup := func() {
		defer dir.Close()
		for name, expected := range generated {
			st, e := dir.Lstat(name)
			if e == nil && st.Mode().IsRegular() && st.Size() == int64(len(expected)) {
				if b, e := dir.ReadFile(name); e == nil && bytes.Equal(b, []byte(expected)) {
					_ = dir.Remove(name)
				}
			}
		}
	}
	for path, body := range p.Files {
		name := filepath.FromSlash(path)
		if !filepath.IsLocal(name) {
			cleanup()
			return nil, errors.New("配置文件名无效")
		}
		if e = dir.MkdirAll(filepath.Dir(name), 0700); e != nil {
			cleanup()
			return nil, e
		}
		f, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			cleanup()
			if errors.Is(err, fs.ErrExist) {
				return nil, fmt.Errorf("配置文件已存在，请检查正在运行的客户端或手工更改的 %s", filepath.Join(home, name))
			}
			return nil, err
		}
		_, err = io.WriteString(f, body)
		closed := f.Close()
		if err != nil || closed != nil {
			_ = dir.Remove(name)
			cleanup()
			return nil, errors.New("无法写入客户端配置")
		}
		generated[name] = body
	}
	return cleanup, nil
}
