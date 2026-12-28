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
		"import gguf,einops,torch,peft,diffusers,datasets,transformers;print(torch.__version__,transformers.__version__)",
	)
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	} else {
		t.Log(string(out))
	}
}

func TestTrainingFlavors(t *testing.T) {
	cases := []struct {
		os, arch string
		plans    []string
	}{
		{"darwin", "arm64", []string{"auto", "mlx", "cpu"}},
		{"windows", "amd64", []string{"auto", "cuda", "cuda128", "xpu", "cpu"}},
		{"linux", "amd64", []string{"auto", "cuda", "cuda128", "rocm", "xpu", "cpu"}},
	}
	for _, item := range cases {
		actual := []string{}
		for _, f := range flavors(item.os, item.arch) {
			actual = append(actual, f.ID)
		}
		if strings.Join(actual, ",") != strings.Join(item.plans, ",") {
			t.Fatal(item, actual)
		}
		for _, k := range actual[1:] {
			pkgs, only, verify := trainingPackages(k, item.os)
			values := strings.Join(append(pkgs, only...), " ")
			if !strings.Contains(values, "torch==") || !strings.Contains(verify, baseCheck) ||
				strings.Contains(verify, "from unsloth import ") != (k != "cpu") {
				t.Fatal(k, pkgs, verify)
			}
			if strings.Contains(values, "coremltools==") != (k == "mlx") {
				t.Fatal(k, values)
			}
			if k != "cpu" && !strings.Contains(values, "unsloth==") {
				t.Fatal(k)
			}
			if k == "xpu" || k == "rocm" {
				if !strings.Contains(values, "--torch-backend "+k) || len(only) != 2 ||
					strings.Contains(values, "xformers") {
					t.Fatal(k, values)
				}
			}
		}
	}
	if _, e := ResolveTrainingFlavor("https://unexpected.invalid"); e == nil {
		t.Fatal("untrusted backend")
	}
}
func TestPrivateRuntimes(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"training-1", "training-2", "training-broken", "untrusted"} {
		dir := filepath.Join(root, "envs", name)
		py := venvPython(dir)
		if e := os.MkdirAll(filepath.Dir(py), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(py, []byte("dummy"), 0700); e != nil {
			t.Fatal(e)
		}
		if name != "training-broken" {
			if e := os.WriteFile(filepath.Join(dir, "bqtraining"), []byte("cpu"), 0600); e != nil {
				t.Fatal(e)
			}
		}
	}
	if items := Environments(root); len(items) != 2 || items[0].Backend != "cpu" {
		t.Fatal(items)
	}
}

func TestTrainingWheelResolution(t *testing.T) {
	if os.Getenv("BQTRAIN_WHEEL_TEST") != "1" {
		t.Skip("opt in to checking public GPU wheel metadata")
	}
	for _, tc := range []struct{ system, id, platform string }{
		{"linux", "rocm", "x86_64-manylinux_2_39"},
		{"linux", "xpu", "x86_64-manylinux_2_39"},
		{"linux", "cuda", "x86_64-manylinux_2_39"},
		{"linux", "cuda128", "x86_64-manylinux_2_39"},
		{"windows", "xpu", "x86_64-pc-windows-msvc"},
		{"windows", "cuda", "x86_64-pc-windows-msvc"},
		{"windows", "cuda128", "x86_64-pc-windows-msvc"},
		{"windows", "cpu", "x86_64-pc-windows-msvc"},
		{"linux", "cpu", "x86_64-manylinux_2_39"},
	} {
		t.Run(tc.system+"-"+tc.id, func(t *testing.T) {
			t.Parallel()
			pkgs, _, _ := trainingPackages(tc.id, tc.system)
			args := []string{
				"--no-config",
				"--no-progress",
				"pip",
				"compile",
				"--python-version",
				"3.13",
				"--python-platform",
				tc.platform,
				"--default-index",
				"https://pypi.org/simple",
				"--no-build",
			}
			var deps []string
			for n := 0; n < len(pkgs); n++ {
				if pkgs[n] == "--torch-backend" {
					args = append(args, pkgs[n], pkgs[n+1])
					n++
					continue
				}
				deps = append(deps, pkgs[n])
			}
			cmd := exec.CommandContext(t.Context(), UV(), append(args, "-")...)
			cmd.Dir = t.TempDir()
			cmd.Stdin = strings.NewReader(strings.Join(deps, "\n"))
			raw, e := cmd.CombinedOutput()
			if e != nil {
				t.Fatal(e, string(raw[:min(2048, len(raw))]))
			}
			for _, line := range strings.Split(string(raw), "\n") {
				if strings.HasPrefix(line, "torch==") || strings.HasPrefix(line, "torchvision==") {
					t.Log(line)
				}
			}
		})
	}
}

func TestRetainTrainingLibrary(t *testing.T) {
	for _, system := range []string{"linux", "windows"} {
		t.Run(system, func(t *testing.T) {
			dir := t.TempDir()
			site, cli := "lib/python3.13/site-packages", "../../../bin/unsloth"
			if system == "windows" {
				site, cli = "Lib/site-packages", "../../Scripts/unsloth.exe"
			}
			info := "unsloth-" + strings.TrimPrefix(core, "unsloth==") + ".dist-info/"
			path := func(n string) string { return filepath.Join(dir, site, n) }
			var manifest strings.Builder
			files := []string{"unsloth/__init__.py", info + "METADATA", info + "RECORD", cli, info + "entry_points.txt", "extras/app/main.py", "extras/cli.py"}
			for _, file := range append(files, "extras/other.py") {
				if err := os.MkdirAll(filepath.Dir(path(file)), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path(file), nil, 0600); err != nil {
					t.Fatal(err)
				}
				if file != "extras/other.py" {
					manifest.WriteString(file + ",,\n")
				}
			}
			if err := os.WriteFile(path(info+"RECORD"), []byte(manifest.String()), 0600); err != nil {
				t.Fatal(err)
			}
			if err := retainTrainingLibrary(dir, system); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path(info + "RECORD"))
			if err != nil || strings.Count(string(got), "\n") != 3 {
				t.Fatal(string(got), err)
			}
			for i, file := range append(files, "extras/other.py") {
				_, err := os.Stat(path(file))
				if i < 3 || i == len(files) {
					if err != nil {
						t.Fatal(file, err)
					}
				} else if !os.IsNotExist(err) {
					t.Fatal(file, err)
				}
			}
		})
	}
}
