package native

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const gpuInventory = "0, GPU-1234, first, 8192, 4096\n1, GPU-2456, second, 16384, 8192\n2, GPU-2567, third, 32768, 16384\n"

func TestGoTrainingPlan(t *testing.T) {
	cards, selectors := visibleGPUs(gpuInventory, "2,GPU-123", true)
	if len(cards) != 2 || cards[0]["name"] != "third" || cards[1]["index"] != 1 || num(cards[1], "free_gb") != 4 {
		t.Fatal(cards)
	}
	state := &trainingState{device: "cuda", cards: cards, gpuSelectors: selectors}
	for _, test := range []struct {
		input M
		want  string
	}{
		{M{}, "2"},
		{M{"gpu_ids": nil}, "2"},
		{M{"gpu_ids": []any{1.0}}, "GPU-123"},
		{M{"parallel_mode": "layer_split"}, "2,GPU-123"},
		{M{"gpu_ids": []any{1.0, 0.0}}, "GPU-123,2"},
		{M{"gpu_ids": []any{1.0, 1.0}}, ""},
		{M{"gpu_ids": []any{2.0}}, ""},
		{M{"gpu_ids": []any{0.5}}, ""},
		{M{"gpu_ids": "0,1"}, ""},
		{M{"gpu_ids": []any{1.0}, "parallel_mode": "layer_split"}, ""},
		{M{"gpu_ids": []any{0.0, 1.0}, "parallel_mode": "single"}, ""},
		{M{"gpu_ids": []any{0.0, 1.0}, "is_embedding": true}, ""},
		{M{"gpu_ids": []any{0.0, 1.0}, "rl_method": "dpo"}, ""},
	} {
		got, err := state.workerDevices(test.input)
		if got != test.want || (err == nil) != (test.want != "") {
			t.Fatalf("%v: mask %q · %v", test.input, got, err)
		}
	}
	for _, mask := range []string{"", "-1", "GPU-2", "4,1"} {
		if a, b := visibleGPUs(gpuInventory, mask, true); len(a) != 0 || len(b) != 0 {
			t.Fatal(mask, a, b)
		}
	}
	a, b := visibleGPUs(gpuInventory, "", false)
	if len(a) != 3 || b[1] != "GPU-2456" {
		t.Fatal(a, b)
	}
	a, b = visibleGPUs(gpuInventory, "1,-1,2", true)
	if len(a) != 1 || b[0] != "1" {
		t.Fatal(a, b)
	}
	cpu := trainingState{device: "mlx"}
	if p, e := cpu.plan(M{"is_decision": true, "load_in_4bit": true}); e != nil || p["backend"] != "cpu" ||
		len(p["warnings"].([]string)) != 1 {
		t.Fatal(p, e)
	}
}

func TestGoTrainingDeviceIsolation(t *testing.T) {
	s, m := trainingFixture(t)
	t.Setenv("CUDA_VISIBLE_DEVICES", "2,0")
	s.training.cards, s.training.gpuSelectors = visibleGPUs(gpuInventory, os.Getenv("CUDA_VISIBLE_DEVICES"), true)
	s.training.device = "cuda"
	m["gpu_ids"] = []int{1}
	m["model_name"] = "gpu-fixture"
	agentAPI(t, s, "POST", "train/start", m, 200)
	state := waitTrain(t, s, "training")
	if obj(state["details"])["backend"] != "cuda" {
		t.Fatal(state)
	}
	agentAPI(t, s, "POST", "train/stop", M{"expected_job_id": state["job_id"]}, 200)
	waitTrain(t, s, "stopped")
}

func TestGoTrainingGroupFailures(t *testing.T) {
	if cpuRankLimit() < 2 {
		t.Skip("needs two CPU ranks")
	}
	s, m := trainingFixture(t)
	s.training.device = "cpu"
	s.training.cards = nil
	m["parallel_mode"] = "ddp"
	m["model_name"] = "ddp-fixture"
	m["cpu_processes"] = 2
	m["world_size"] = 64 // a client cannot control how many workers Go launches
	id := str(agentAPI(t, s, "POST", "train/start", m, 200), "job_id")
	live := waitTrain(t, s, "training")
	if num(obj(live["details"]), "step") != 1 || num(obj(live["details"]), "world_size") != 2 {
		t.Fatal(live)
	}
	deadline := time.Now().Add(time.Second * 3)
	for len(s.additionalTrainingPIDs()) != 1 {
		if time.Now().After(deadline) {
			t.Fatal("missing secondary PID")
		}
		time.Sleep(10 * time.Millisecond)
	}
	agentAPI(t, s, "POST", "train/stop", M{"expected_job_id": id, "save": false}, 200)
	waitTrain(t, s, "stopped")
	m["start_request_id"] = "ddp-failure"
	m["model_name"] = "rank-failure"
	agentAPI(t, s, "POST", "train/start", m, 200)
	failed := waitTrain(t, s, "failed")
	if !strings.Contains(str(failed, "error"), "rank-one-error") || s.TrainingPID() != 0 ||
		len(s.additionalTrainingPIDs()) != 0 {
		t.Fatal(failed)
	}
	for _, glob := range []string{".ddp-*", ".worker-*"} {
		if paths, _ := filepath.Glob(join(s.root, glob)); len(paths) != 0 {
			t.Fatal("unreaped processes", paths)
		}
	}
}

func TestGoTrainingCUDAOptions(t *testing.T) {
	env := unslothEnvironment(
		M{
			"gguf_int8_base":          "on",
			"block_cuda_graphs":       "off",
			"async_checkpoint":        true,
			"nvtx_ranges":             true,
			"offload_optimizer_state": true,
			"LD_PRELOAD":              "injected",
		},
	)
	want := "UNSLOTH_DEFAULT_PACKING=0 UNSLOTH_ASYNC_CHECKPOINT=1 UNSLOTH_OFFLOAD_OPTIMIZER_STATE=1 UNSLOTH_NVTX=1 UNSLOTH_GGUF_LORA_INT8=1 UNSLOTH_BLOCK_CUDAGRAPHS=0"
	if strings.Join(env, " ") != want {
		t.Fatal(env)
	}
}

func TestGoTrainingGPUTelemetry(t *testing.T) {
	live := "0, GPU-a, first, 4096, 2048, 51, 65, 100.82\n1, GPU-b, second, 16384, 1024, 86, [N/A], 205.45"
	cards, ids := visibleGPUs(live, "GPU-b,0", true)
	if len(cards) != 2 || ids[0] != "GPU-b" || cards[0]["temperature_c"] != nil ||
		num(cards[0], "gpu_utilization_pct") != 86 ||
		num(cards[0], "vram_used_gb") != 15 ||
		cards[1]["power_draw_w"] != 100.82 {
		t.Fatal(cards, ids)
	}
}

func TestGoTrainingParameterBounds(t *testing.T) {
	for _, bad := range []M{
		{"is_decision": true, "is_embedding": true},
		{"lora_dropout": 1.0}, {"max_seq_length": 1.0}, {"warmup_ratio": 1.1},
		{"use_dora": true, "use_loftq": true}, {"dataset_slice_start": 4.0, "dataset_slice_end": 3.0},
		{"offload_layers": 2.0}, {"offload_optimizer_state": true},
		{"enable_tensorboard": true, "tensorboard_dir": "../outside"},
		{"rl_method": "grpo", "grpo": M{"rewards": []any{M{"type": "unknown"}}, "num_generations": 2.0}, "batch_size": 2.0},
		{"rl_method": "grpo", "grpo": M{"rewards": []any{M{"type": "exact_match"}}, "num_generations": 2.3}, "batch_size": 2.0},
	} {
		if e := validateTrainingOptions(0, bad, "cpu"); e == nil {
			t.Fatal("invalid options accepted", bad)
		}
	}
	if err := validateTrainingOptions(1, M{"cache_variants": 17.0}, "cpu"); err == nil {
		t.Fatal("unbounded augmentation cache")
	}
}

func TestTrainingObjectiveBounds(t *testing.T) {
	grpo := func(weights ...any) M {
		rules := []any{}
		for _, w := range weights {
			rule := M{"type": "exact_match"}
			if w != "default" {
				rule["weight"] = w
			}
			rules = append(rules, rule)
		}
		return M{"rl_method": "grpo", "batch_size": 2.0, "grpo": M{"num_generations": 2.0, "rewards": rules}}
	}
	for _, m := range []M{
		{"loraplus_lr_ratio": 1025.0}, {"embedding_learning_rate": 1.0},
		{"training_type": "Continued Pretraining", "target_modules": []any{"embed_tokens", "lm_head"}},
		{"rl_method": "dpo", "max_seq_length": 128.0, "preference": M{"max_prompt_length": 128.0}},
		{"rl_method": "orpo", "preference": M{"beta": 0.0}},
		{"rl_method": "kto", "batch_size": 1.0}, {"rl_method": "kto", "batch_size": 2.0, "preference": M{"undesirable_weight": -1.0}},
		grpo(0.0, 0.0), grpo("ten"), grpo(-101.0), grpo(nil),
	} {
		if e := validateTrainingOptions(0, m, "cpu"); e == nil {
			t.Error("accepted", m)
		}
	}
	for _, m := range []M{
		{"loraplus_lr_ratio": 1024.0, "embedding_learning_rate": 0.00001},
		{"training_type": "Continued Pretraining", "target_modules": []any{"embed_tokens", "q_proj"}},
		{"rl_method": "kto", "batch_size": 1.0, "preference": M{"loss_type": "apo_zero_unpaired"}},
		grpo(-2.0, 0.0), grpo("default"),
	} {
		if e := validateTrainingOptions(0, m, "cpu"); e != nil {
			t.Error(m, e)
		}
	}
}
