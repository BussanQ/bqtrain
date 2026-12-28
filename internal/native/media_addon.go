package native

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"bqtrain/internal/engines"
	"bqtrain/internal/hostenv"
)

// Set up optional compute modules in a private directory. The selected
// training interpreter may be shared with other projects and is never edited.
type mediaAddon struct {
	id, imports string
	wheels      []string
}

func (a mediaAddon) path(s *Service) string {
	fingerprint := sha256.Sum256([]byte(s.TrainingPython() + "\x00" + strings.Join(a.wheels, "\x00")))
	return join(s.root, "envs", "media", fmt.Sprintf("%s-%x", a.id, fingerprint[:10]))
}
func (a mediaAddon) installed(s *Service) bool {
	path := a.path(s)
	b, e := os.ReadFile(join(path, ".ready"))
	return e == nil && string(b) == a.id
}
func (a mediaAddon) install(ctx context.Context, s *Service) error {
	py, uv := s.TrainingPython(), hostenv.UV()
	if py == "" || uv == "" {
		return errors.New("请先配置 uv 与独立计算环境")
	}
	if a.installed(s) {
		return nil
	}
	root := join(s.root, "envs", "media")
	if e := os.MkdirAll(root, 0700); e != nil {
		return e
	}
	dest := a.path(s)
	dir, e := os.MkdirTemp(root, ".install-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	run := func(bin string, args ...string) error {
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = dir
		cmd.Env = append(
			engines.Environment(),
			"UV_NO_PROGRESS=1",
			"HF_HOME="+dir,
			"HF_HUB_OFFLINE=1",
			"TRANSFORMERS_OFFLINE=1",
			"TORCH_FORCE_WEIGHTS_ONLY_LOAD=1",
			"DO_NOT_TRACK=1",
		)
		var last string
		err := hostenv.RunInstaller(cmd, func(line string) { last = line })
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return fmt.Errorf("%w %s", err, last)
		}
		return nil
	}
	args := []string{
		"--no-config",
		"--no-progress",
		"pip",
		"install",
		"--target",
		dir,
		"--python",
		py,
		"--link-mode",
		"copy",
		"--no-deps",
		"--only-binary",
		":all:",
	}
	if e = run(uv, append(args, a.wheels...)...); e != nil {
		return fmt.Errorf("安装额外计算库失败（%w）", e)
	}
	if e = run(py, "-IB", "-c", "import sys;sys.path.append(sys.argv[1]);"+a.imports, dir); e != nil {
		return fmt.Errorf("组件导入自检失败（%w）", e)
	}
	if s.TrainingPython() != py {
		return errors.New("计算环境已切换，请重试")
	}
	if e = hostenv.WritePrivate(join(dir, ".ready"), []byte(a.id)); e != nil {
		return e
	}
	return os.Rename(dir, dest)
}
