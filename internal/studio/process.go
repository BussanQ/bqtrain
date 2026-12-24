package studio

import (
	"bufio"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed launch.py
var launcher []byte

type Process struct {
	TaskWorker string
	folderKey  []byte
	PID        int
	done       chan struct{}
	once       sync.Once
	cmd        *exec.Cmd
	err        error
	ready      chan string
}

var sensitive = regexp.MustCompile("(?i)password|credential|secret|authorization|bearer |(access|refresh|api|hf)[_-]?(key|token)|[?&](token|key)=|sk-[a-zA-Z0-9_-]{12,}|hf_[a-zA-Z0-9]{12,}")

func SafeLine(line string) string {
	if sensitive.MatchString(line) {
		return "[已隐藏凭据相关日志]"
	}
	line = strings.TrimSpace(line)
	if len(line) > 2048 {
		line = line[:2048] + "…"
	}
	return strings.ToValidUTF8(line, "")
}

func Launch(root string, c Config, log func(string)) (*Process, string, error) {
	if err := c.Validate(); err != nil {
		return nil, "", err
	}
	python := interpreter(root, c)
	if python == "" {
		return nil, "", errors.New("未找到 Studio Python 环境，请安装运行时或选择解释器")
	}
	if err := os.MkdirAll(filepath.Join(root, "studio"), 0700); err != nil {
		return nil, "", err
	}
	script := filepath.Join(root, "launch.py")
	if err := WritePrivate(script, launcher); err != nil {
		return nil, "", err
	}
	pass, init, err := credential(root)
	if err != nil {
		return nil, "", err
	}
	key := make([]byte, 32)
	rand.Read(key)
	worker := "bq-studio-" + rand.Text()
	options, _ := json.Marshal(map[string]any{"task_worker": worker, "folder_key": base64.RawURLEncoding.EncodeToString(key), "port": c.Port, "parent": os.Getpid(), "init": init, "tools": c.Tools})
	stdin := string(options) + "\n"
	if init {
		stdin += pass + "\n"
	}
	cmd := exec.Command(python, "-I", "-B", "-u", "-X", "utf8", script)
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = environment(root, python, c)
	isolate(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, "", err
	}
	cmd.Stderr = cmd.Stdout
	if err = cmd.Start(); err != nil {
		return nil, "", err
	}
	p := &Process{TaskWorker: worker, folderKey: key, PID: cmd.Process.Pid, cmd: cmd, done: make(chan struct{}), ready: make(chan string, 1)}
	go func() {
		scanner := bufio.NewReaderSize(stdout, 65536)
		sent := false
		for {
			raw, partial, err := scanner.ReadLine()
			if err != nil {
				break
			}
			line := string(raw)
			for partial && err == nil {
				_, partial, err = scanner.ReadLine()
			}
			if !sent && strings.HasPrefix(line, "BQTRAIN_PORT=") {
				port, err := strconv.ParseUint(strings.TrimPrefix(line, "BQTRAIN_PORT="), 10, 16)
				if err == nil && port > 0 {
					p.ready <- fmt.Sprintf("http://127.0.0.1:%d", port)
					sent = true
					continue
				}
			}
			if safe := SafeLine(line); safe != "" {
				log(safe)
			}
		}
		p.err = cmd.Wait()
		close(p.done)
	}()
	return p, pass, nil
}

func (p *Process) WaitReady(ctx context.Context) (string, error) {
	select {
	case origin := <-p.ready:
		return origin, nil
	case <-p.done:
		return "", p.ExitError()
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
func (p *Process) Done() <-chan struct{} { return p.done }
func (p *Process) ExitError() error {
	<-p.done
	if p.err != nil {
		return fmt.Errorf("Studio 进程退出（%w），请查看启动日志", p.err)
	}
	return errors.New("Studio 服务已退出")
}
func (p *Process) Stop() {
	p.once.Do(func() {
		select {
		case <-p.done:
			return
		default:
		}
		interrupt(p.cmd)
		select {
		case <-p.done:
			return
		case <-time.After(12 * time.Second):
			killGroup(p.cmd)
			<-p.done
		}
	})
}
