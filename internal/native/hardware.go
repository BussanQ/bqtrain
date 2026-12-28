package native

import (
	"math"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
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
	lastAPI atomic.Int64
	gpuAt   time.Time
	gpus    []M
	at      time.Time
	totals  map[string]uint64
	procs   map[int]*process.Process
}

func gb(n uint64) float64 { return math.Round(float64(n)/(1<<30)*100) / 100 }

// IOAccelerator counters are optional and independent. Keep byte counts
// exact, including zero. Neither is a capacity or a dedicated VRAM reading.
type appleCounters struct {
	util, used, allocated, budget float64
}

func (c appleCounters) device(name string) M {
	d := M{"index": 0, "name": name, "shared_memory": true}
	if c.util >= 0 && c.util <= 100 {
		d["gpu_utilization_pct"] = c.util
	}
	addBytes := func(key string, n float64) {
		if n >= 0 && n < 1<<53 && n == math.Trunc(n) {
			d[key] = uint64(n)
		}
	}
	addBytes("gpu_memory_in_use_bytes", c.used)
	addBytes("gpu_memory_allocated_bytes", c.allocated)
	if c.budget > 0 {
		addBytes("metal_recommended_working_set_bytes", c.budget)
	}
	return d
}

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
	interval := 3 * time.Second
	if isAccelerator(s.training.device) {
		backend = s.training.device
	} else if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		backend = "mlx"
		interval = 750 * time.Millisecond
	}
	// The monitor, hardware and live endpoints normally arrive together.
	// Cache even failed reads briefly, never extend a previous good sample.
	if time.Since(mon.gpuAt) >= interval {
		switch backend {
		case "mlx":
			mon.gpus = []M{readAppleGPU().device(name)}
		case "cpu":
			mon.gpus = []M{}
		default:
			mon.gpus = s.training.monitorCards(s.ctx)
		}
		mon.gpuAt = time.Now()
	}
	devices := mon.gpus
	out := M{
		"export_supported": true, "adapter_export_supported": true,
		"q4nx_converter": q4nxConverter() != "" && s.q4nxPython() != "",
		"device_backend": backend,
		"backend":        backend,
		"devices":        devices,
		"gpu":            M{"devices": devices, "sampled_at": mon.gpuAt.UnixMilli()},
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
		out["last_api_at"] = s.monitor.lastAPI.Load()
		out["sampled_at"] = now()
		out["cpu"] = M{"usage_percent": usage, "physical_count": physical, "logical_count": runtime.NumCPU()}
		ram := M{
			"total_gb":     gb(vm.Total),
			"used_gb":      gb(vm.Used),
			"available_gb": gb(vm.Available),
			"percent_used": vm.UsedPercent,
		}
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

	pids = s.monitorResidents(out, pids)
	procs := map[int]*process.Process{}
	data := []M{}
	for _, id := range pids {
		if id <= 0 || procs[id] != nil {
			continue
		}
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

// Query each account separately, without holding any other Service.mu. The
// owner can see that memory is in use elsewhere, never the other model's ID,
// path, pid, engine, account or activity details.
func (s *Service) monitorResidents(out M, pids []int) []int {
	var grant apiGrant
	allowed := true
	if s.member != nil {
		var err error
		grant, err = s.member.grant()
		allowed = err == nil
	}
	residents := []M{}
	other := false
	s.mu.Lock()
	if job := s.loading; job != nil {
		item := M{"phase": str(job.progress, "phase"), "fraction": job.progress["fraction"]}
		if s.member == nil {
			item["name"] = job.id
		}
		out["loading_model"] = item
	}
	for _, srv := range s.models {
		if srv.privateHelper {
			continue
		}
		if s.member != nil && (!allowed || !grant.allowsModel(srv.publicID(), srv.repo)) {
			other = true
			continue
		}
		pids = append(pids, srv.pid)
		item := M{
			"id":           srv.id,
			"name":         srv.displayName(),
			"engine":       srv.engine,
			"pid":          srv.pid,
			"active":       s.inUse(srv),
			"stopping":     srv.stopping,
			"estimated":    srv.estimated,
			"context":      srv.ctx,
			"instance":     srv.instance,
			"quant":        srv.q,
			"model_format": srv.format,
			"api_loaded":   srv.apiLoaded,
		}
		if s.member != nil {
			item["chat_id"] = srv.publicID()
		}
		residents = append(residents, item)
	}
	s.mu.Unlock()
	host := s
	if s.member != nil {
		host = s.member.host
	}
	check := func(_, v any) bool {
		instance := v.(*Service)
		if instance == s {
			return true
		}
		instance.mu.Lock()
		for _, candidate := range instance.models {
			if !candidate.privateHelper {
				other = true
				break
			}
		}
		instance.mu.Unlock()
		return !other
	}
	if check(nil, host) {
		host.accountsOnline.Range(check)
	}
	out["models"], out["other_models_in_use"] = residents, other
	return pids
}
