package native

import (
	"math"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
	gnet "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"
)

type monitor struct {
	sync.Mutex
	gpuAt  time.Time
	gpus   []M
	at     time.Time
	totals map[string]uint64
	procs  map[int]*process.Process
}

func gb(n uint64) float64 { return math.Round(float64(n)/(1<<30)*100) / 100 }

func (s *Service) system(p string, pid int) (any, error) {
	mon := &s.monitor
	mon.Lock()
	defer mon.Unlock()
	vm, e := mem.VirtualMemory()
	if e != nil {
		return nil, e
	}
	name := runtime.GOARCH
	if data, _ := cpu.Info(); len(data) > 0 {
		name = data[0].ModelName
	}
	backend := "cpu"
	devices := []M{}
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		backend = "mlx"
		devices = append(devices, M{
			"index":                0,
			"name":                 name,
			"shared_memory":        true,
			"memory_total_gb":      gb(vm.Total),
			"vram_total_gb":        gb(vm.Total),
			"vram_free_gb":         gb(vm.Available),
			"vram_used_gb":         gb(vm.Used),
			"vram_utilization_pct": vm.UsedPercent,
		})
	}
	if s.training.device == "cuda" {
		backend = "cuda"
		if time.Since(mon.gpuAt) > 3*time.Second {
			mon.gpus = s.training.liveCards(s.ctx)
			mon.gpuAt = time.Now()
		}
		devices = mon.gpus
	}
	out := M{
		"export_supported": true, "adapter_export_supported": true,
		"q4nx_converter": q4nxConverter() != "" && s.q4nxPython() != "",
		"device_backend": backend,
		"backend":        backend,
		"devices":        devices,
		"gpu":            M{"devices": devices},
		"cpu_count":      runtime.NumCPU(),
		"versions":       M{"Go": runtime.Version(), "OS": runtime.GOOS, "arch": runtime.GOARCH},
	}
	if p == "system/hardware" {
		return out, nil
	}
	if p == "system" {
		percent, _ := cpu.Percent(0, false)
		usage := 0.0
		if len(percent) > 0 {
			usage = percent[0]
		}
		physical, _ := cpu.Counts(false)
		out["cpu"] = M{"usage_percent": usage, "physical_count": physical, "logical_count": runtime.NumCPU()}
		ram := M{"total_gb": gb(vm.Total), "used_gb": gb(vm.Used), "available_gb": gb(vm.Available), "percent_used": vm.UsedPercent}
		if swap, e := mem.SwapMemory(); e == nil {
			ram["swap_used_gb"] = gb(swap.Used)
			ram["swap_total_gb"] = gb(swap.Total)
		}
		out["memory"] = ram
		if d, e := disk.Usage(s.root); e == nil {
			out["disk"] = M{"free_gb": gb(d.Free), "total_gb": gb(d.Total), "percent_used": d.UsedPercent}
		}
		out["uptime_seconds"], _ = host.Uptime()
		return out, nil
	}
	pids := append([]int{os.Getpid()}, s.additionalTrainingPIDs()...)
	if pid != 0 {
		pids = append(pids, pid)
	}
	s.mu.Lock()
	for _, srv := range s.models {
		pids = append(pids, srv.pid)
	}
	s.mu.Unlock()
	procs := map[int]*process.Process{}
	data := []M{}
	for _, id := range pids {
		pr := mon.procs[id]
		if pr == nil {
			pr, _ = process.NewProcess(int32(id))
		}
		if pr == nil {
			continue
		}
		procs[id] = pr
		n, _ := pr.Name()
		threads, _ := pr.NumThreads()
		usage, _ := pr.Percent(0)
		rss, _ := pr.MemoryInfo()
		if rss != nil {
			data = append(data, M{"pid": id, "name": n, "rss_bytes": rss.RSS, "cpu_percent": usage, "threads": threads})
		}
	}
	mon.procs = procs
	totals := map[string]uint64{}
	if net, _ := gnet.IOCounters(false); len(net) > 0 {
		totals["recv"] = net[0].BytesRecv
		totals["sent"] = net[0].BytesSent
	}
	io, _ := disk.IOCounters()
	for _, d := range io {
		totals["read"] += d.ReadBytes
		totals["write"] += d.WriteBytes
	}
	elapsed := time.Since(mon.at).Seconds()
	rate := func(k string) any {
		if v, ok := mon.totals[k]; ok && totals[k] >= v && elapsed > 0 {
			return float64(totals[k]-v) / elapsed
		}
		return nil
	}
	out["network"] = M{"recv_bytes_per_s": rate("recv"), "sent_bytes_per_s": rate("sent")}
	out["disk"] = M{"read_bytes_per_s": rate("read"), "write_bytes_per_s": rate("write")}
	mon.totals = totals
	mon.at = time.Now()
	out["sampled_at"] = now()
	cores, _ := cpu.Percent(0, true)
	out["cpu"] = M{"name": name, "per_core_percent": cores}
	out["process"] = M{"processes": data}
	return out, nil
}
