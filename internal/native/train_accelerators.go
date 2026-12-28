package native

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Probe through the selected compute library, only on a machine that may
// have an alternate accelerator. The workspace can always open without it.
const torchInventory = `import json,torch
device = "xpu" if hasattr(torch, "xpu") and torch.xpu.is_available() else "rocm" if torch.version.hip and torch.cuda.is_available() else ""
rows = []
if device:
    api = torch.xpu if device=="xpu" else torch.cuda
    for i in range(api.device_count()):
        props=api.get_device_properties(i)
        total=int(props.total_memory)
        try: free=int(api.mem_get_info(i)[0])
        except Exception: free=None
        rows.append(dict(name=api.get_device_name(i),total=total,free=free))
print(json.dumps(dict(device=device,cards=rows)))`

func (s *Service) torchAccelerators() {
	t := &s.training
	if t.device != "cpu" || runtime.GOOS == "darwin" {
		return
	}
	py := s.TrainingPython()
	if py == "" {
		return
	}
	if runtime.GOOS == "linux" {
		_, drm := os.Stat("/dev/dri")
		_, kfd := os.Stat("/dev/kfd")
		if drm != nil && kfd != nil {
			return
		}
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, "-IB", "-c", torchInventory)
	cmd.Env = workerEnvironment(py, s.root, s.cache(), s.endpoint())
	data, err := cmd.Output()
	if err != nil {
		return
	}
	var probe struct {
		Device string
		Cards  []struct {
			Name  string
			Total uint64
			Free  *uint64
		}
	}
	if json.Unmarshal(data, &probe) != nil || len(probe.Cards) == 0 || probe.Device != "rocm" && probe.Device != "xpu" {
		return
	}
	mask := os.Getenv("ZE_AFFINITY_MASK")
	if probe.Device == "rocm" {
		mask = os.Getenv("HIP_VISIBLE_DEVICES")
		if mask == "" {
			mask = os.Getenv("CUDA_VISIBLE_DEVICES")
		}
	}
	ids := logicalAcceleratorIDs(mask, len(probe.Cards))
	if len(ids) == 0 {
		return
	}
	cards := []M{}
	for i, item := range probe.Cards {
		c := M{"index": i, "name": item.Name, "total_gb": gb(item.Total), "vram_total_gb": gb(item.Total)}
		if item.Free != nil && *item.Free <= item.Total {
			c["free_gb"], c["vram_free_gb"], c["vram_used_gb"] = gb(*item.Free), gb(*item.Free), gb(item.Total-*item.Free)
		}
		cards = append(cards, c)
	}
	t.device, t.cards, t.gpuSelectors = probe.Device, cards, ids
}
func logicalAcceleratorIDs(mask string, n int) []string {
	if mask == "" {
		ids := make([]string, n)
		for i := range n {
			ids[i] = strconv.Itoa(i)
		}
		return ids
	}
	ids := strings.Split(mask, ",")
	if len(ids) != n {
		return nil
	}
	used := map[string]bool{}
	for i, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || id == "-1" || used[id] || strings.ContainsAny(id, ";\n=\x00") {
			return nil
		}
		used[id] = true
		ids[i] = id
	}
	return ids
}
func acceleratorMask(backend, ids string) []string {
	switch backend {
	case "rocm":
		return []string{"HIP_VISIBLE_DEVICES=" + ids, "CUDA_VISIBLE_DEVICES=" + ids}
	case "xpu":
		return []string{"ZE_AFFINITY_MASK=" + ids}
	default:
		return []string{"CUDA_VISIBLE_DEVICES=" + ids}
	}
}
