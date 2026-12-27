package hostenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrainingEnvironment(t *testing.T) {
	if os.Getenv("BQTRAIN_INSTALL_TEST") != "1" {
		t.Skip("opt in to download training libraries into a temporary workspace")
	}
	root := t.TempDir()
	var logs []string
	if e := Install(t.Context(), root, func(line string) { logs = append(logs, line) }); e != nil {
		t.Fatal(e, strings.Join(logs, "\n"))
	}
	py := InstalledPython(root)
	if py == "" || !strings.HasPrefix(py, filepath.Join(root, "envs", "training-")) {
		t.Fatal("private environment missing")
	}
	cmd := exec.CommandContext(
		t.Context(),
		py,
		"-IB",
		"-c",
		"import sys,importlib.util,gguf,einops,torch,peft,diffusers,datasets,transformers;assert importlib.util.find_spec('studio') is None;assert not any(k=='studio' or k.startswith('studio.') for k in sys.modules);print(torch.__version__,transformers.__version__)",
	)
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	} else {
		t.Log(string(out))
	}
}
