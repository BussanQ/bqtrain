package native

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestGoTrainingParallelLayouts(t *testing.T) {
	for _, backend := range []string{"cuda", "rocm", "xpu"} {
		cards, devices := visibleGPUs(gpuInventory, "2,0", true)
		state := trainingState{device: backend, cards: cards, gpuSelectors: devices}
		for _, mode := range advancedParallel {
			m := M{"parallel_mode": mode, "parallel_spec": "tp=2", "gpu_ids": []any{1.0, 0.0}}
			plan, e := state.plan(m)
			if e != nil || plan["launcher"] != "go" || plan["world_size"] != 2 || plan["mode"] != mode ||
				plan["distributed_backend"] != collective(backend) {
				t.Fatal(plan, e)
			}
			m["world_size"] = 2
			env := unslothEnvironment(m)
			if !slices.Contains(env, "UNSLOTH_PARALLEL="+str(plan, "spec")) {
				t.Fatalf("%v %v", plan, env)
			}
			if mask, e := state.workerDevices(m); e != nil || mask != "0,2" {
				t.Fatal(mask, e)
			}
		}
	}
	for _, spec := range []string{"tp=3", "dp=2,tp=4", "cp=3", "pp=1,pp=2", "tp=2,ep=2", "dp=4,fsdp=1,ep=2", "x=1", "tp=1\nX=1", "dp=4,dp_shard=2", "dp_replicate=4,fsdp=1", "pp_schedule=unsupported", "pp=4,pp_schedule=interleaved1f1b", "cp=4,cp_backend=custom", "ep=3"} {
		if _, e := parseLayout("custom", spec, 4); e == nil {
			t.Fatalf("accepted %q", spec)
		}
	}
	spec, e := parseLayout("custom", "pp=2,tp_size=2,cp=2,fsdp=1", 16)
	if e != nil || spec.Data != 2 || spec.Context != 2 || spec.Tensor != 2 || spec.Pipeline != 2 || !spec.Shard {
		t.Fatal(spec, e)
	}
	if spec.validate(M{"num_attention_heads": 3}, M{}) == nil {
		t.Fatal("invalid TP")
	}
	if l, e := parseLayout("ep", "", 4); e != nil || l.validate(M{"num_experts": 6}, M{}) == nil {
		t.Fatal("invalid EP")
	}
	if !slices.Equal(logicalAcceleratorIDs("2,0", 2), []string{"2", "0"}) || logicalAcceleratorIDs("1", 2) != nil {
		t.Fatal("visibility mask expanded")
	}
}

func TestUnslothParallelEnvironment(t *testing.T) {
	if os.Getenv("BQTRAIN_UNSLOTH_TEST") != "1" {
		t.Skip("set BQTRAIN_UNSLOTH_TEST with the independent Unsloth environment")
	}
	py := hostenv.Interpreter(t.TempDir(), hostenv.Config{})
	cases := []string{}
	for _, mode := range advancedParallel {
		layout, e := parseLayout(mode, "dp=2,tp=2", 4)
		if e != nil {
			t.Fatal(e)
		}
		cases = append(cases, layout.Spec)
	}
	b, _ := json.Marshal(cases)
	cmd := exec.CommandContext(t.Context(), py, "-IB", "-c", `import json,sys
from unsloth.parallel_env import parse_parallel_spec,translate
for spec in json.loads(sys.argv[1]):
    env=translate(parse_parallel_spec(spec),{"WORLD_SIZE":"4"})
    if not env: raise ValueError(spec)
print("layout-ok")
`, string(b))
	cmd.Env = append(os.Environ(), "HF_HUB_OFFLINE=1", "UNSLOTH_DISABLE_STATISTICS=1")
	out, e := cmd.CombinedOutput()
	if e != nil || !strings.Contains(string(out), "layout-ok") {
		t.Fatalf("%v %s", e, out)
	}
}
