package native

import (
	"os"
	"strings"
	"testing"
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
