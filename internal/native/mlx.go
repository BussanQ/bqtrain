package native

import (
	"context"
	_ "embed"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

//go:embed inference_worker.py
var inferenceWorker string

//go:embed mlx_acceleration.py
var mlxAcceleration string

func (s *Service) mlxPython() string {
	if py := str(obj(s.get("bq_runtime", nil)), "python"); py != "" {
		return py
	}
	if py := os.Getenv("BQTRAIN_MLX_PYTHON"); py != "" {
		return py
	}
	py := join(s.root, "mlx", "bin", "python")
	if _, err := os.Stat(py); err == nil {
		return py
	}
	return s.TrainingPython()
}

func mlxEnv() []string {
	env := []string{"HF_HUB_OFFLINE=1", "HF_HUB_DISABLE_TELEMETRY=1", "TOKENIZERS_PARALLELISM=false"}
	for _, k := range []string{"PATH", "HOME", "TMPDIR", "LANG", "LC_ALL", "CUDA_VISIBLE_DEVICES", "ROCR_VISIBLE_DEVICES", "HIP_VISIBLE_DEVICES", "ZE_AFFINITY_MASK", "ONEAPI_DEVICE_SELECTOR", "LD_LIBRARY_PATH", "SystemRoot", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "TEMP", "TMP"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func checkPython(py string) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("独立 MLX 需要 Apple Silicon Mac")
	}
	st, e := os.Stat(py)
	if e != nil || !filepath.IsAbs(py) || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
		return errors.New("请在推理与资源中指定已安装 mlx-lm 的 Python 绝对路径")
	}
	return nil
}

func probeMLX(ctx context.Context, py string) (string, error) {
	if err := checkPython(py); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, "-IB", "-c", `from importlib.metadata import version
from mlx_lm import load, stream_generate
from mlx_lm.sample_utils import make_logits_processors, make_sampler
from mlx import core
import inspect
assert "trust_remote_code" in inspect.signature(load).parameters
print(version("mlx-lm"))`)
	cmd.Env = mlxEnv()
	b, e := cmd.Output()
	if e != nil {
		return "", errors.New("无法导入 mlx-lm、采样组件或 MLX，请检查解释器、依赖和 Metal 环境")
	}
	return strings.TrimSpace(string(b)), nil
}

func pythonEngine(id string) bool {
	return id == "mlx-lm" || id == "mlx-vlm" || id == "transformers"
}
func probeApple(ctx context.Context, py, engine string) (string, error) {
	if engine != "mlx-vlm" {
		return probeMLX(ctx, py)
	}
	if err := checkPython(py); err != nil {
		return "", err
	}
	ctx, stop := context.WithTimeout(ctx, 50*time.Second)
	defer stop()
	cmd := exec.CommandContext(
		ctx,
		py,
		"-IB",
		"-c",
		"from importlib.metadata import version; from mlx_vlm import load,stream_generate;print(version('mlx-vlm'))",
	)
	cmd.Env = mlxEnv()
	buf, err := cmd.Output()
	if err != nil {
		return "", errors.New("请安装独立的 mlx-vlm 并检查 Metal 环境")
	}
	return strings.TrimSpace(string(buf)), nil
}
