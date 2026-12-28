package hostenv

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestTrainingCandidateCommit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX uv fixture")
	}
	root, bin := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	fake := filepath.Join(bin, "uv")
	// Never install packages or run a real Python interpreter in this test.
	if e := os.WriteFile(fake, []byte(`#!/bin/sh
set -eu
if [ "$3" = venv ]; then
 /bin/mkdir -p "$6/bin" "$6/lib/python3.13/site-packages/studio"
 echo '#!/bin/sh' > "$6/bin/python"
 echo 'exit 0' >> "$6/bin/python"
 /bin/chmod 700 "$6/bin/python"
elif [ "$3" != pip ]; then
 exit 2
fi
`), 0700); e != nil {
		t.Fatal(e)
	}
	if UV() != fake {
		t.Fatal("uv fixture missing")
	}
	log := func(s string) { t.Log(s) }
	if err := InstallTraining(t.Context(), root, "cpu", log); err != nil {
		t.Fatal(err)
	}
	previous := InstalledPython(root)
	info := TrainingInstallPlan(root, previous)
	if previous == "" || !info.Managed || !info.Existing || info.Broken || info.Repair != "cpu" {
		t.Fatal(info)
	}
	if _, e := os.Stat(filepath.Join(filepath.Dir(filepath.Dir(previous)), "lib/python3.13/site-packages/studio")); !os.IsNotExist(
		e,
	) {
		t.Fatal(e)
	}
	bad := errors.New("fixture save failed")
	var discarded string
	err := InstallAndSelect(t.Context(), root, "cpu", log, func(file, flavor string) error {
		if InstalledPython(root) != previous || flavor != "cpu" || file == previous {
			t.Fatal("premature activation")
		}
		discarded = file
		return bad
	})
	if err != bad || discarded == "" || executable(discarded) || InstalledPython(root) != previous ||
		len(Environments(root)) != 1 {
		t.Fatal(err)
	}
	if err = InstallAndSelect(t.Context(), root, info.Repair, log, func(file, flavor string) error {
		return (Config{Python: file, TrainingBackend: flavor}).Save(root)
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(root)
	if err != nil || cfg.Python == previous || cfg.Python != InstalledPython(root) || len(Environments(root)) != 2 ||
		!executable(previous) {
		t.Fatal(cfg, err)
	}
	if err = os.Rename(previous, previous+".broken"); err != nil {
		t.Fatal(err)
	}
	removed := TrainingInstallPlan(root, previous)
	if !removed.Broken || !removed.Managed || removed.Repair != "cpu" {
		t.Fatal(removed)
	}
}
