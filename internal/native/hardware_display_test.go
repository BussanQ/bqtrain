package native

import (
	"math"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMonitorDisplay(t *testing.T) {
	s := testService(t)
	if s.monitor.lastAPI.Load() != 0 {
		t.Fatal("unexpected activity")
	}
	finish := s.trackAPI(apiGrant{preview: true}, "preview", "/v1/chat/completions", "model")
	finish("completed", M{})
	if s.monitor.lastAPI.Load() != 0 {
		t.Fatal("preview activated API overlay")
	}
	finish = s.trackAPI(apiGrant{}, "api", "/v1/chat/completions", "model")
	finish("cancelled", M{})
	if s.monitor.lastAPI.Load() <= 0 {
		t.Fatal("missing activity stamp")
	}
	s.mu.Lock()
	s.models = append(s.models, &server{id: "fixture", engine: "simulated", pid: os.Getpid(), ctx: 4096, estimated: 1024})
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.models = nil; s.mu.Unlock() }()
	result, err := s.system("system/live", 0)
	if err != nil {
		t.Fatal(err)
	}
	rows := obj(result)["models"].([]M)
	if len(rows) != 1 || rows[0]["name"] != "fixture" || num(rows[0], "context") != 4096 {
		t.Fatal(rows)
	}
	if procs := obj(obj(result)["process"])["processes"].([]M); len(procs) != 1 {
		t.Fatal("duplicate PID", procs)
	}
}
func TestMonitorDeviceFixture(t *testing.T) {
	rows, _ := visibleGPUs("0, GPU-a, simulated, 8192, 2048, 60, 56, 90", "", false)
	if len(rows) != 1 || rows[0]["memory_total_gb"] != 8.0 || rows[0]["vram_utilization_pct"] != 75.0 {
		t.Fatal(rows)
	}
	rows, _ = visibleGPUs("0, GPU-b, simulated, NaN, invalid, 80, 60, 99", "", false)
	if len(rows) != 1 || rows[0]["vram_utilization_pct"] != nil {
		t.Fatal(rows)
	}
}

func TestMonitorAccountPrivacy(t *testing.T) {
	s := testService(t)
	member, _ := workspaceAccount(t, s, "viewer")
	assign := func(account *Service, models ...*server) {
		account.mu.Lock()
		account.models = models
		account.mu.Unlock()
	}
	defer assign(member)
	defer assign(s)
	assign(
		s,
		&server{id: "hidden-owner", pid: 1001, key: "secret-owner", name: "owner-private"},
		&server{id: "helper-private", privateHelper: true, pid: 1003},
	)
	own := &server{
		id:        "visible",
		repo:      "Fixture/base",
		name:      "account-private",
		pid:       1002,
		instance:  "host-identity",
		key:       "private-worker-key",
		q:         "Q4",
		apiLoaded: true,
	}
	assign(member, own, &server{id: "denied", name: "revoked", repo: "forbidden/repo", pid: 1004})
	snapshot := func(account *Service, pid int, hidden ...string) M {
		out := M{}
		pids := account.monitorResidents(out, nil)
		raw := encode(out)
		for _, v := range hidden {
			if strings.Contains(raw, v) {
				t.Fatal(v, raw)
			}
		}
		if len(pids) != 1 || pids[0] != pid || len(out["models"].([]M)) != 1 || out["other_models_in_use"] != true {
			t.Fatal(out, pids)
		}
		return out
	}
	snapshot(s, 1001, "viewer", "account-private", "host-identity", "1002", "secret-owner", "helper-private")
	m := snapshot(
		member,
		1002,
		"hidden-owner",
		"owner-private",
		"secret-owner",
		"1001",
		"private-worker-key",
		"revoked",
		"1004",
	)
	entry := m["models"].([]M)[0]
	if entry["instance"] != "host-identity" || entry["chat_id"] != own.publicID() || entry["api_loaded"] != true ||
		entry["quant"] != "Q4" {
		t.Fatal(entry)
	}
	assign(member)
	out := M{}
	s.monitorResidents(out, nil)
	if out["other_models_in_use"] != false {
		t.Fatal(out)
	}
}
func TestUnloadInstance(t *testing.T) {
	a := &server{id: "repo/model", q: "Q8", pid: 10, instance: "first"}
	b := &server{id: a.id, q: "Q4", pid: 20, instance: "second"}
	s := &Service{models: []*server{a, b}}
	for _, tc := range []struct {
		id   string
		args M
		want *server
	}{
		{a.id, M{}, a},
		{a.id, M{"expected_pid": 20}, b},
		{a.id, M{"expected_pid": 20, "expected_instance": "second"}, b},
		{a.id, M{"expected_pid": 20, "expected_instance": "previous"}, nil},
		{a.id, M{"expected_pid": 0}, nil},
		{a.id, M{"expected_instance": "first"}, nil},
		{a.id + ":Q4", M{"expected_pid": 10}, nil},
		{"unrelated", M{"expected_pid": 20}, nil},
	} {
		got, e := s.unloadCandidate(tc.id, tc.args)
		if got != tc.want || (e != nil) != (tc.want == nil) {
			t.Error(tc.id, tc.args, e)
		}
	}
}

func TestMonitorAppleCounters(t *testing.T) {
	card := appleCounters{0, 0, 3 << 30, 5 << 30}.device("Apple")
	if card["gpu_utilization_pct"] != 0.0 || card["gpu_memory_in_use_bytes"] != uint64(0) ||
		card["gpu_memory_allocated_bytes"] != uint64(3<<30) || card["metal_recommended_working_set_bytes"] != uint64(5<<30) ||
		card["shared_memory"] != true || strings.Contains(encode(card), "vram") {
		t.Fatal(card)
	}
	for _, invalid := range []float64{-1, 101.5, math.Inf(1), math.NaN()} {
		card := appleCounters{invalid, invalid, 0, 0}.device("Apple")
		if card["gpu_utilization_pct"] != nil || card["gpu_memory_in_use_bytes"] != nil ||
			card["gpu_memory_allocated_bytes"] != uint64(0) || card["metal_recommended_working_set_bytes"] != nil {
			t.Fatal(card)
		}
	}
}

func TestMonitorCUDAReadings(t *testing.T) {
	const sample = "0, GPU-a, first, 8192, 4096, 0, 50, 0, 3072\n1, GPU-b, second, 2048, [N/A], 101, NaN, -3, [N/A]"
	rows, _ := visibleGPUs(sample, "GPU-b,0,MIG-partition", true)
	if len(rows) != 3 || rows[0]["name"] != "second" || rows[1]["index"] != 1 || rows[1]["gpu_utilization_pct"] != 0.0 ||
		rows[1]["vram_used_gb"] != 3.0 || rows[1]["vram_utilization_pct"] != 37.5 || rows[1]["power_draw_w"] != 0.0 ||
		rows[2]["vram_total_gb"] != nil || strings.Contains(encode(rows), "GPU-b") {
		t.Fatal(rows)
	}
	for _, k := range []string{"gpu_utilization_pct", "temperature_c", "power_draw_w", "vram_used_gb", "vram_free_gb", "vram_utilization_pct"} {
		if rows[0][k] != nil || rows[2][k] != nil {
			t.Fatal(k, rows)
		}
	}
}

func TestMonitorGPUAPI(t *testing.T) {
	s := testService(t)
	// No external Python or studio process is configured in the test workspace.
	for _, path := range []string{"system", "system/live", "system/hardware"} {
		res := agentAPI(t, s, "GET", path, nil, 200)
		gpu := obj(res["gpu"])
		if num(gpu, "sampled_at") <= 0 || encode(res["devices"]) != encode(gpu["devices"]) {
			t.Fatal(path, gpu)
		}
		if res["device_backend"] == "mlx" {
			if len(list(gpu["devices"])) != 1 || obj(list(gpu["devices"])[0])["shared_memory"] != true ||
				strings.Contains(encode(gpu), "vram") {
				t.Fatal(path, gpu)
			}
		}
	}
	// Simulate a CUDA driver disappearing after a good sample.
	t.Setenv("PATH", t.TempDir())
	tr := &s.training
	tr.device = "cuda"
	tr.cards, tr.gpuSelectors = visibleGPUs(gpuInventory, "2,0", true)
	s.monitor.gpuAt, s.monitor.gpus = time.Now(), tr.cards
	read := func() M { return obj(agentAPI(t, s, "GET", "system", nil, 200)["gpu"]) }
	cached := read()
	if cached["sampled_at"] != float64(s.monitor.gpuAt.UnixMilli()) || obj(list(cached["devices"])[0])["vram_used_gb"] != 16.0 {
		t.Fatal(cached)
	}
	s.monitor.gpuAt = time.Now().Add(-4 * time.Second)
	devices := list(read()["devices"])
	if len(devices) != 2 || obj(devices[0])["name"] != "third" || obj(devices[0])["vram_total_gb"] != 32.0 ||
		obj(devices[0])["vram_used_gb"] != nil || tr.cards[0]["free_gb"] != 16.0 {
		t.Fatal(devices, tr.cards)
	}
}
