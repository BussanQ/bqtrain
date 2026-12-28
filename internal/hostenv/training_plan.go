package hostenv

import (
	"path/filepath"
	"strings"

	"github.com/shirou/gopsutil/v4/disk"
)

// TrainingPlan is passive: describing an installation never runs an
// interpreter, downloads dependencies or probes an accelerator.
type TrainingPlan struct {
	Existing  bool   `json:"existing"`
	Managed   bool   `json:"managed"`
	Broken    bool   `json:"broken"`
	Backend   string `json:"backend"`
	Detected  string `json:"detected"`
	Repair    string `json:"repair"`
	FreeBytes uint64 `json:"free_bytes,omitempty"`
}

func TrainingInstallPlan(root, python string) TrainingPlan {
	detected, _ := ResolveTrainingFlavor("auto")
	v := TrainingPlan{
		Existing: python != "",
		Broken:   python != "" && !executable(python),
		Detected: detected,
		Repair:   detected,
	}
	if stat, err := disk.Usage(root); err == nil {
		v.FreeBytes = stat.Free
	}
	if python == "" {
		return v
	}
	base := filepath.Dir(filepath.Dir(python))
	if filepath.Dir(base) == filepath.Join(root, "envs") && strings.HasPrefix(filepath.Base(base), "training-") &&
		python == venvPython(base) {
		if backend := InstalledTrainingFlavor(python); backend != "" {
			v.Managed = true
			v.Backend = backend
			if id, err := ResolveTrainingFlavor(backend); err == nil {
				v.Repair = id
			} else {
				v.Broken = true
			}
		}
	}
	return v
}
