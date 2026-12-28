package native

import (
	"bufio"
	"context"
	goembed "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"bqtrain/internal/hostenv"
)

//go:embed worker/*.py
var trainingWorker goembed.FS

// A worker has one operation, no HTTP service and no DB access. Model libraries
// may print arbitrary diagnostics, so only framed events update job state.
func (s *Service) runWorker(
	ctx context.Context,
	op string,
	payload M,
	started func(int),
	consume func(M) error,
) (M, error) {
	if op == "preview" || op == "decision" {
		release, e := s.compute.reserve(ctx, op, false, false, nil)
		if e != nil {
			return nil, e
		}
		defer release()
	}
	return s.runRank(ctx, op, payload, started, consume, trainingRank{})
}

func (s *Service) runRank(
	ctx context.Context,
	op string,
	payload M,
	started func(int),
	consume func(M) error,
	rank trainingRank,
) (M, error) {
	py := s.TrainingPython()
	compress := op == "compress" || op == "compression-probe"
	if path := os.Getenv("BQTRAIN_COMPRESSION_PYTHON"); compress && path != "" {
		if st, err := os.Stat(path); err != nil || !filepath.IsAbs(path) || !st.Mode().IsRegular() {
			return nil, errors.New("请检查 BQTRAIN_COMPRESSION_PYTHON 解释器路径")
		}
		py = path
	}
	if py == "" {
		return nil, errors.New("请先在运行环境安装训练库或选择独立 Python 解释器")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	temp, e := os.MkdirTemp(s.root, ".worker-*")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(temp)
	files, e := trainingWorker.ReadDir("worker")
	if e != nil {
		return nil, e
	}
	for _, entry := range files {
		b, e := trainingWorker.ReadFile("worker/" + entry.Name())
		if e != nil {
			return nil, e
		}
		if e = os.WriteFile(join(temp, entry.Name()), b, 0600); e != nil {
			return nil, e
		}
	}
	cmd := exec.CommandContext(ctx, py, "-IBu", join(temp, "main.py"), op)
	cmd.Dir = temp
	endpoint := s.endpoint()
	if stamp, ok := payload["_verified_hub"].(*verifiedTrainingHub); ok &&
		(stamp.endpoint != endpoint || s.source() != "huggingface") {
		return nil, errors.New("模型源已更改，请重新打开仓库或切回原来源")
	}
	cmd.Env = append(workerEnvironment(py, s.root, s.cache(), endpoint), rank.environment()...)
	prepareMCP(cmd)
	cmd.WaitDelay = 4 * time.Second
	// Never put credentials on the command line, in the run config or logs.
	req, _ := http.NewRequestWithContext(ctx, "GET", "/", nil)
	req.Header.Set("X-HF-Token", str(payload, "hf_token"))
	var token string
	if s.member != nil {
		cmd.Env = append(
			cmd.Env,
			"HOME="+s.root,
			"USERPROFILE="+s.root,
			"XDG_CACHE_HOME="+join(s.root, ".cache"),
			"HF_HUB_DISABLE_IMPLICIT_TOKEN=1",
			"HF_DATASETS_OFFLINE=1",
			"WANDB_DISABLED=true",
			"TORCH_FORCE_WEIGHTS_ONLY_LOAD=1",
		)
	}
	if op == "render" || op == "transfer" || op == "media-convert" || op == "upscale" || op == "transcribe" ||
		op == "decision" ||
		compress ||
		s.member != nil {
		cmd.Env = append(cmd.Env, "HF_HUB_OFFLINE=1", "TRANSFORMERS_OFFLINE=1")
	} else if op != "runtime" {
		token, e = s.auth(req, endpoint)
		if e != nil {
			return nil, e
		}
	}
	backend := s.training.device
	if op == "render" || op == "transfer" {
		ids, e := s.training.renderDevices(payload)
		if e != nil {
			return nil, e
		}
		if ids != "" {
			cmd.Env = append(cmd.Env, acceleratorMask(backend, ids)...)
		}
	}
	if op == "train" || op == "diffusion" || op == "draft" {
		backend = s.training.backend(payload)
		if op == "draft" && backend == "mlx" {
			backend = "cpu"
		}
		if isAccelerator(backend) {
			devices, err := s.training.workerDevices(payload)
			if err != nil {
				return nil, err
			}
			cmd.Env = append(cmd.Env, acceleratorMask(backend, devices)...)
			if op == "train" {
				cmd.Env = append(cmd.Env, unslothEnvironment(payload)...)
			}
		}
	}
	review, err := s.workerReview(op, payload, endpoint)
	if err != nil {
		return nil, err
	}
	input := M{"config": payload, "backend": backend, "token": token, "parent": os.Getpid(), "review": review}
	cmd.Stdin = strings.NewReader(encode(input))
	pipe, e := cmd.StdoutPipe()
	if e != nil {
		return nil, e
	}
	cmd.Stderr = cmd.Stdout
	if e = cmd.Start(); e != nil {
		return nil, fmt.Errorf("启动训练解释器失败，请检查运行环境：%w", e)
	}
	if started != nil {
		started(cmd.Process.Pid)
	}
	secrets := []string{
		token,
		str(payload, "wandb_token"),
		str(obj(payload["s3_config"]), "secret_access_key"),
		str(obj(payload["s3_config"]), "access_key_id"),
	}
	clean := func(line string) string {
		for _, k := range secrets {
			if k != "" {
				line = strings.ReplaceAll(line, k, "***")
			}
		}
		return hostenv.SafeLine(line)
	}
	scanner := bufio.NewScanner(pipe)
	training := op == "train" || op == "diffusion"
	if training {
		scanner.Split(splitTrainingLines)
	}
	var lastMeter time.Time
	scanner.Buffer(make([]byte, 65536), 16<<20)
	var result M
	var last, problem string
	var consumeErr error
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "BQ_EVENT ") {
			if training && strings.Contains(line, "B/s") {
				if meter := trainingMeter(line); meter != nil {
					if consume != nil &&
						(time.Since(lastMeter) >= 250*time.Millisecond || meter["bytes_done"] == meter["bytes_total"]) {
						lastMeter = time.Now()
						if consumeErr = consume(meter); consumeErr != nil {
							break
						}
					}
					continue
				}
			}
			if strings.TrimSpace(line) != "" {
				last = clean(line)
				s.workerLog(op, rank.index, last)
			}
			continue
		}
		var event M
		if json.Unmarshal([]byte(line[9:]), &event) != nil || event == nil {
			consumeErr = errors.New("训练进程返回无效事件")
			break
		}
		if msg := str(event, "message"); msg != "" {
			event["message"] = clean(msg)
			s.workerLog(op, rank.index, str(event, "message"))
		}
		switch event["event"] {
		case "result":
			result = event
		case "error":
			problem = str(event, "message")
		default:
			if consume != nil {
				if consumeErr = consume(event); consumeErr != nil {
					break
				}
			}
		}
		if consumeErr != nil {
			break
		}
	}
	if consumeErr == nil {
		consumeErr = scanner.Err()
	}
	if consumeErr != nil {
		cancel()
		_ = pipe.Close()
	}
	e = cmd.Wait()
	if consumeErr != nil {
		return nil, consumeErr
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if problem != "" {
		return nil, errors.New(problem)
	}
	if e != nil {
		return nil, fmt.Errorf("计算进程异常退出 (%w) %s", e, last)
	}
	if result == nil {
		return nil, errors.New("计算进程未返回完成事件")
	}
	return result, nil
}
func workerEnvironment(py, root, cache, endpoint string) []string {
	env := []string{
		"PATH=" + filepath.Dir(py) + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HF_HOME=" + join(root, "huggingface"), "HF_HUB_CACHE=" + cache, "HF_ENDPOINT=" + endpoint,
		"HF_HUB_DISABLE_TELEMETRY=1", "TOKENIZERS_PARALLELISM=false", "UNSLOTH_DISABLE_STATISTICS=1",
		"PYTORCH_ENABLE_MPS_FALLBACK=1",
	}
	for _, key := range []string{"HOME", "USER", "LANG", "LC_ALL", "TMPDIR", "TEMP", "TMP", "SystemRoot", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "SSL_CERT_FILE", "REQUESTS_CA_BUNDLE", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "CUDA_HOME", "CUDA_VISIBLE_DEVICES", "ROCR_VISIBLE_DEVICES", "HIP_VISIBLE_DEVICES", "ZE_AFFINITY_MASK", "ONEAPI_DEVICE_SELECTOR", "SYCL_DEVICE_FILTER", "ONEAPI_ROOT", "ROCM_HOME", "HIP_PATH", "LD_LIBRARY_PATH", "HF_HUB_OFFLINE", "HF_DATASETS_OFFLINE"} {
		if val, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+val)
		}
	}
	return env
}

// Set library feature switches only for this job and before Unsloth imports.
// No arbitrary user-supplied environment variable is passed to the worker.
func unslothEnvironment(m M) []string {
	env := []string{"UNSLOTH_DEFAULT_PACKING=0"}
	if l, e := parseLayout(str(m, "parallel_mode"), str(m, "parallel_spec"), num(m, "world_size")); e == nil &&
		l.Spec != "" {
		env = append(env, "UNSLOTH_PARALLEL="+l.Spec)
		if l.Shard && m["fsdp2_row_sharded_embedding"] == true {
			env = append(env, "UNSLOTH_FSDP2_ROW_SHARDED_EMBEDDING=1")
		}
		if l.Interleaved {
			env = append(env, "UNSLOTH_PP_KEEP_REPLICA=0")
		}
	}
	if str(m, "rl_method") == "grpo" {
		switch cap := str(obj(m["grpo"]), "kl_cap"); cap {
		case "clamp", "linear", "none":
			env = append(env, "UNSLOTH_GRPO_KL_CAP="+cap)
		}
	}
	for _, feature := range [][2]string{
		{"async_checkpoint", "UNSLOTH_ASYNC_CHECKPOINT"},
		{"offload_optimizer_state", "UNSLOTH_OFFLOAD_OPTIMIZER_STATE"},
		{"offload_expert_lora_lower_rank", "UNSLOTH_OFFLOAD_EXPERT_LORA_LOWER_RANK"},
		{"nvtx_ranges", "UNSLOTH_NVTX"},
		{"fp8_experts_keep_sm80", "UNSLOTH_FP8_EXPERTS_KEEP_SM80"},
	} {
		if m[feature[0]] == true {
			env = append(env, feature[1]+"=1")
		}
	}
	for _, feature := range [][2]string{{"gguf_int8_base", "UNSLOTH_GGUF_LORA_INT8"}, {"block_cuda_graphs", "UNSLOTH_BLOCK_CUDAGRAPHS"}} {
		switch str(m, feature[0]) {
		case "on":
			env = append(env, feature[1]+"=1")
		case "off":
			env = append(env, feature[1]+"=0")
		}
	}
	return env
}
