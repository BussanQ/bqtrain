package native

import (
	"strings"
	"testing"
)

func TestParallelOffloadStatistics(t *testing.T) {
	if cpuRankLimit() < 2 {
		t.Skip("needs two mock ranks")
	}
	s, c := trainingFixture(t)
	c["model_name"] = "offload-fixture"
	c["world_size"] = 2
	c["parallel_mode"] = "ddp"
	s.training.device = "cpu"
	c["backend"] = "cpu"
	j := &trainingJob{id: "test", active: true, plan: M{"world_size": 2, "gpu_ids": []any{3.0, 1.0}}}
	progress := 0
	result, e := s.runTrainingGroup(t.Context(), "train", c, func(int, int) {}, func(event M) error {
		switch event["event"] {
		case "offload":
			j.recordOffload(event)
		case "progress":
			progress += num(event, "step")
		}
		return nil
	})
	if e != nil || progress != 1 || result["primary"] != true {
		t.Fatalf("%v %d %v", e, progress, result)
	}
	s.training.Lock()
	s.training.jobs[0] = j
	s.training.Unlock()
	snap := agentAPI(t, s, "GET", "train/offload", nil, 200)
	s.training.Lock()
	s.training.jobs[0] = nil
	s.training.Unlock()
	if snap["job_id"] != "test" || snap["optimizer"] != true || num(snap, "layers") != 2 ||
		strings.Contains(encode(snap), "not-public") {
		t.Fatal(snap)
	}
	ranks := list(snap["ranks"])
	if len(ranks) != 2 {
		t.Fatal(snap)
	}
	for i, expected := range []int{3, 1} {
		report := obj(ranks[i])
		group := obj(list(report["groups"])[0])
		row := obj(list(group["positions"])[0])
		if num(report, "rank") != i || num(row, "device") != expected || row["state"] != "copying" ||
			num(obj(group["window"]), "copies") != 5 {
			t.Fatal(report)
		}
	}
	if agentAPI(t, s, "GET", "train/offload", nil, 200)["active"] != false {
		t.Fatal("stale report")
	}
}

func TestOffloadRejectStale(t *testing.T) {
	j := &trainingJob{}
	group := M{
		"positions":    []any{M{"index": 2.0, "device": 4.0, "state": "untrusted"}, M{"index": 2.0}, M{"index": -1.0}},
		"total_layers": 6.0,
		"current":      -2.0,
		"window":       M{"stall_ms": -1.0, "copy_ms": 9.0, "layer": 4.0},
	}
	j.recordOffload(M{"step": 3, "groups": []any{group}})
	before := encode(j.offloadSnapshot())
	j.recordOffload(M{"step": 2, "layers": 77})
	if before != encode(j.offloadSnapshot()) || !strings.Contains(before, `"layers":1`) ||
		strings.Contains(before, "untrusted") ||
		strings.Contains(before, "stall_ms") ||
		strings.Contains(before, "current") ||
		strings.Contains(before, "device") {
		t.Fatal(before)
	}
	j.recordOffload(M{"step": 4, "layers": 10})
	if num(j.offloadSnapshot(), "layers") != 10 {
		t.Fatal("older library fallback")
	}
}
