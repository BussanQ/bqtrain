package native

import (
	"net/http"
	"os"
	"runtime"
	"strings"

	"github.com/shirou/gopsutil/v4/mem"

	"bqtrain/internal/engines"
	"bqtrain/internal/hostenv"
)

func (s *Service) about(r *http.Request, m M) (any, error) {
	local := s.owner() && s.member == nil && !location(r.Context()).Remote &&
		r.Context().Value(limitedRemoteKey{}) != true
	if r.Method == "POST" {
		if !local || m["action"] != "release" {
			return nil, noAccess
		}
		return hostenv.CurrentRelease(r.Context())
	}
	if r.Method != "GET" {
		return nil, pass
	}
	build := hostenv.ApplicationBuild()
	if !local {
		build.Revision, build.When, build.Modified = "", "", false
	}
	info := M{
		"build":      build,
		"repository": hostenv.Repository,
		"license":    "MIT",
		"backend":    s.training.device,
		"cpu_count":  runtime.NumCPU(),
	}
	if vm, e := mem.VirtualMemory(); e == nil {
		info["ram_bytes"] = vm.Total
	}
	devices := []M{}
	for _, card := range s.training.cards {
		devices = append(devices, M{"name": card["name"], "vram_gb": card["total_gb"], "index": card["index"]})
	}
	info["devices"] = devices
	info["unified"] = s.training.device == "mlx"
	if !local {
		return info, nil
	}
	py := s.TrainingPython()
	info["training"] = py != ""
	info["training_backend"] = hostenv.InstalledTrainingFlavor(py)
	info["packages"] = hostenv.PackageVersions(py)
	dir, origin := s.engineDir()
	s.engineMu.Lock()
	version := ""
	if dir != "" && dir == s.versionDir {
		version = s.version
	}
	s.engineMu.Unlock()
	if dir != "" && version == "" {
		if root, e := os.OpenRoot(dir); e == nil {
			if f, e := openWorkspaceFile(root, ".bq-version"); e == nil {
				data := make([]byte, 64)
				n, _ := f.Read(data)
				f.Close()
				if t := strings.TrimSpace(string(data[:n])); len(t) < 64 && strings.HasPrefix(t, "b") && len(t) > 1 &&
					strings.Trim(t[1:], "0123456789") == "" {
					version = t
				}
			}
			root.Close()
		}
	}
	info["llama"] = M{"available": dir != "", "version": version, "source": origin}
	items := []M{}
	store := s.engineStore()
	for _, id := range append(engines.IDs(), engines.Audio, engines.Whisper) {
		st := store.InstalledVersion(id)
		if st != "" {
			items = append(items, M{"id": id, "name": store.Platform.Release(id).Name, "version": st})
		}
	}
	info["installed"] = items
	return info, nil
}
