package native

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"bqtrain/internal/hostenv"
)

type maskWorker struct {
	folder  string
	input   io.WriteCloser
	replies chan M
	done    chan struct{}
	cancel  context.CancelFunc
	trace   *managedTail
	used    time.Time // protected by media.mu
}

func (w *maskWorker) alive() bool {
	select {
	case <-w.done:
		return false
	default:
		return true
	}
}
func (w *maskWorker) request(ctx context.Context, m M) (M, error) {
	if m != nil {
		if _, e := io.WriteString(w.input, encode(m)+"\n"); e != nil {
			w.cancel()
			return nil, errors.New("分割进程已退出")
		}
	}
	select {
	case <-ctx.Done():
		w.cancel()
		return nil, ctx.Err()
	case <-w.done:
		return nil, fmt.Errorf("分割模型加载失败，请检查依赖、显存和文件。%s", w.trace.message())
	case response := <-w.replies:
		if err := str(response, "error"); err != "" {
			return nil, fmt.Errorf("分割未完成（%s）%s", err, hostenv.SafeLine(str(response, "message")))
		}
		return response, nil
	}
}

func (s *Service) startMask(ctx context.Context, kind, file string) (*maskWorker, error) {
	code, e := trainingWorker.ReadFile("worker/segment.py")
	if e != nil {
		return nil, e
	}
	py := s.TrainingPython()
	if py == "" {
		return nil, errors.New("请先安装含 Transformers 和 PyTorch 的计算环境")
	}
	folder, e := os.MkdirTemp(s.root, ".mask-")
	if e != nil {
		return nil, e
	}
	life, cancel := context.WithCancel(s.ctx)
	w := &maskWorker{
		folder:  folder,
		cancel:  cancel,
		replies: make(chan M, 1),
		done:    make(chan struct{}),
		used:    time.Now(),
		trace:   &managedTail{key: randomID()},
	}
	// A warm segmenter must not occupy the GPU while Go schedules training or
	// generation. Its private pipe accepts only bounded task inputs.
	cmd := exec.CommandContext(life, py, "-IBu", "-c", string(code), kind, filepath.Dir(file), "cpu")
	cmd.Dir = folder
	cmd.Env = append(
		mlxEnv(),
		"OMP_NUM_THREADS=4",
		"MKL_NUM_THREADS=4",
		"TRANSFORMERS_OFFLINE=1",
		"CUDA_VISIBLE_DEVICES=-1",
		"HF_HOME="+folder,
	)
	hostenv.IsolateProcess(cmd)
	cmd.Stderr = w.trace
	out, e := cmd.StdoutPipe()
	if e == nil {
		w.input, e = cmd.StdinPipe()
	}
	if e == nil {
		e = cmd.Start()
	}
	if e != nil {
		cancel()
		_ = os.RemoveAll(folder)
		return nil, e
	}
	s.wg.Go(func() {
		defer close(w.done)
		defer os.RemoveAll(folder)
		defer w.input.Close()
		defer cancel()
		scan := bufio.NewScanner(out)
		scan.Buffer(make([]byte, 4096), 64<<10)
		for scan.Scan() {
			if raw, ok := strings.CutPrefix(scan.Text(), "BQ_MASK "); ok {
				var reply M
				if json.Unmarshal([]byte(raw), &reply) != nil {
					break
				}
				select {
				case w.replies <- reply:
				case <-life.Done():
				}
			}
		}
		cancel()
		_ = cmd.Wait()
	})
	result, e := w.request(ctx, nil)
	if e != nil || result["ready"] != true {
		cancel()
		<-w.done
		if e == nil {
			e = badReply
		}
		return nil, e
	}
	return w, nil
}
func (s *Service) releaseMask(h *visualAssistant) {
	s.media.mu.Lock()
	w := h.worker
	h.worker = nil
	h.variant = ""
	s.media.mu.Unlock()
	if w != nil {
		w.cancel()
		<-w.done
	}
}

func (s *Service) warmMask(ctx context.Context, h *visualAssistant, a assistPackage) (*maskWorker, error) {
	s.media.mu.Lock()
	w := h.worker
	if w != nil && w.alive() && h.variant == a.ID {
		w.used = time.Now()
		s.media.mu.Unlock()
		return w, nil
	}
	s.media.mu.Unlock()
	file := s.assistReady(a)
	if file == "" {
		return nil, errors.New("请先下载分割模型")
	}
	s.releaseMask(h)
	w, e := s.startMask(ctx, a.ID, file)
	if e != nil {
		return nil, e
	}
	s.media.mu.Lock()
	h.worker = w
	h.variant = a.ID
	s.media.mu.Unlock()
	s.wg.Go(func() {
		timer := time.NewTicker(30 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-w.done:
				return
			case <-timer.C:
				s.media.mu.Lock()
				retire := h.worker == w && h.running == nil && time.Since(w.used) > 5*time.Minute
				if retire {
					h.worker = nil
					h.variant = ""
				}
				s.media.mu.Unlock()
				if retire {
					w.cancel()
					return
				}
			}
		}
	})
	return w, nil
}

func maskPrompt(text string) ([]M, error) {
	var include, exclude []M
	for _, line := range strings.Split(text, "\n") {
		raw := strings.TrimSpace(line)
		skip := strings.HasPrefix(raw, "-")
		name := strings.TrimSpace(strings.TrimPrefix(raw, "-"))
		if name == "" {
			continue
		}
		if utf8.RuneCountInString(name) > 120 || len(include)+len(exclude) >= 8 {
			return nil, errors.New("每个目标最多 120 个字符，最多输入 8 行")
		}
		limit := 0
		if last := strings.LastIndex(name, ":"); last > 0 {
			if count, e := strconv.Atoi(strings.TrimSpace(name[last+1:])); e == nil {
				if count < 1 || count > 20 {
					return nil, errors.New("目标数量为 1 到 20")
				}
				limit = count
				name = strings.TrimSpace(name[:last])
			}
		}
		if skip {
			exclude = append(exclude, M{"name": name, "exclude": true})
		} else {
			include = append(include, M{"name": name, "exclude": false, "limit": limit})
		}
	}
	if len(include) == 0 {
		return nil, errors.New("请至少输入一个需要选中的目标")
	}
	return append(include, exclude...), nil
}
func (w *maskWorker) segment(ctx context.Context, m M) (M, error) {
	concepts, e := maskPrompt(str(m, "prompt"))
	if e != nil {
		return nil, e
	}
	if m["threshold"] == nil {
		m["threshold"] = .35
	}
	if e := validateRange(m, "threshold", .01, .99, false); e != nil {
		return nil, e
	}
	ref, e := mediaReference(str(m, "image"), "image", "image")
	if e != nil {
		return nil, e
	}
	dir, e := os.MkdirTemp(w.folder, "image-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(dir)
	input, e := mediaTemp(dir, "input.png", bytes.NewReader(ref.data), mediaPictureMax)
	if e != nil {
		return nil, e
	}
	target := join(dir, "mask.png")
	req := M{
		"source":    input,
		"target":    target,
		"concepts":  concepts,
		"threshold": m["threshold"],
		"invert":    m["invert"] == true,
	}
	if opts, ok := m["_detail"].(detailSettings); ok {
		req["detail"] = true
		req["drop_size"], req["dilation"], req["feather"] = opts.drop, opts.dilation, opts.feather
		for _, concept := range concepts {
			if num(concept, "limit") == 0 {
				concept["limit"] = 8
			}
		}
	}
	result, e := w.request(ctx, req)
	if e != nil {
		return nil, e
	}
	file, e := os.Open(target)
	if e != nil {
		return nil, e
	}
	defer file.Close()
	raw, e := mediaRead(file, mediaPictureMax)
	if e != nil {
		return nil, e
	}
	if _, e = decodeMediaImage(raw); e != nil {
		return nil, e
	}
	result["mask"] = "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)
	result["targets"] = concepts
	return result, nil
}
