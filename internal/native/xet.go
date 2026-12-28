package native

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed xet_worker.py
var xetScript string

type xetProbe struct {
	sync.Mutex
	path      string
	at        time.Time
	available bool
}

func (s *Service) xetPython() string {
	if path := os.Getenv("BQTRAIN_XET_PYTHON"); filepath.IsAbs(path) {
		return path
	}
	return s.TrainingPython()
}
func (s *Service) xetReady() (bool, string) {
	if s.source() != "huggingface" || s.endpoint() != recipeHub {
		return false, "原生 Xet 只用于 Hugging Face 官方源，其他源使用 HTTP。"
	}
	if n, _ := s.get("download_speed_limit_mbps", 0).(float64); n > 0 {
		return false, "设置带宽上限时请使用 HTTP。"
	}
	py := s.xetPython()
	if py == "" {
		return false, "使用原生 Xet 需要包含 huggingface_hub、hf_xet 的 Python 环境。"
	}
	probe := &s.xet
	probe.Lock()
	defer probe.Unlock()
	if probe.path != py || time.Since(probe.at) > time.Minute {
		ctx, cancel := context.WithTimeout(s.ctx, 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, py, "-IB", "-c", `import hf_xet, inspect
from huggingface_hub.file_download import xet_get
assert "_tqdm_bar" in inspect.signature(xet_get).parameters`)
		cmd.Dir = s.root
		cmd.Env = workerEnvironment(py, s.root, s.cache(), recipeHub)
		probe.available = cmd.Run() == nil
		probe.path, probe.at = py, time.Now()
	}
	if !probe.available {
		return false, "所选环境缺少兼容的 huggingface_hub 和 hf_xet，请更新训练环境或配置 BQTRAIN_XET_PYTHON。"
	}
	return true, ""
}

func (s *Service) resolveTransport(o modelOrigin, mode string) (string, error) {
	if mode == "" {
		mode, _ = s.get("download_transport_mode", "auto").(string)
	}
	if mode == "http" {
		return mode, nil
	}
	if mode != "auto" && mode != "xet" {
		return "", errors.New("无效的传输方式")
	}
	available, reason := s.xetReady()
	if available && o.source == "huggingface" && o.endpoint == recipeHub {
		return mode, nil
	}
	if mode == "xet" {
		if reason == "" {
			reason = "下载源已经变更，请刷新后重试"
		}
		return "", errors.New(reason)
	}
	return "http", nil
}

func (s *Service) xetFile(
	ctx context.Context,
	d *download,
	token, rev string,
	meta file,
	output *os.File,
	progress func(int64),
) (bool, error) {
	dir, e := os.MkdirTemp(s.root, ".xet-")
	if e != nil {
		return false, e
	}
	defer os.RemoveAll(dir)
	py := s.xetPython()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, "-IBu", "-c", xetScript)
	cmd.Dir = dir
	cmd.Env = append(
		workerEnvironment(py, s.root, s.cache(), recipeHub),
		"HF_HUB_DISABLE_IMPLICIT_TOKEN=1",
		"HF_HUB_DISABLE_PROGRESS_BARS=1",
	)
	kind := "model"
	if d.owner == "dataset" {
		kind = "dataset"
	}
	cmd.Stdin = strings.NewReader(
		encode(M{"repo": d.repo, "kind": kind, "file": meta.Name, "revision": rev, "size": meta.Size, "token": token}),
	)
	prepareMCP(cmd)
	cmd.WaitDelay = 3 * time.Second
	pipe, e := cmd.StdoutPipe()
	if e != nil {
		return false, e
	}
	if e = cmd.Start(); e != nil {
		return false, errors.New("无法启动 Xet 传输")
	}
	var shown int64
	var ready, plain bool
	timer := time.AfterFunc(3*time.Minute, cancel)
	defer timer.Stop()
	scan := bufio.NewScanner(pipe)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if line == "HTTP" {
			plain = true
			continue
		}
		if line == "READY" {
			ready = true
			continue
		}
		n, e := strconv.ParseInt(line, 10, 64)
		if e != nil || n < shown || n > meta.Size {
			continue
		}
		timer.Reset(3 * time.Minute)
		progress(n - shown)
		shown = n
	}
	if scan.Err() != nil {
		cancel()
	}
	e = cmd.Wait()
	if e != nil || !ready {
		progress(-shown)
		if e == nil && plain {
			return false, nil
		}
		return false, temporaryFailure{errors.New("Xet 分块传输失败，请检查网络或改用 HTTP")}
	}
	input, e := os.Open(join(dir, "transfer"))
	if e != nil {
		progress(-shown)
		return false, e
	}
	defer input.Close()
	if st, e := input.Stat(); e != nil || !st.Mode().IsRegular() || st.Size() != meta.Size {
		progress(-shown)
		return false, errors.New("Xet 返回的文件大小与仓库清单不一致")
	}
	buf := make([]byte, 256<<10)
	for {
		if e = ctx.Err(); e != nil {
			return false, e
		}
		n, err := input.Read(buf)
		if n > 0 {
			if _, e = output.Write(buf[:n]); e != nil {
				return false, e
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return false, err
		}
	}
	progress(meta.Size - shown)
	s.mu.Lock()
	d.xetUsed = true
	s.mu.Unlock()
	return true, nil
}
