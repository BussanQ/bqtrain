package native

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func writeMLXFixture(t *testing.T, root string) weight {
	t.Helper()
	if e := os.MkdirAll(root, 0700); e != nil {
		t.Fatal(e)
	}
	header := M{}
	data := []byte{}
	add := func(name string, shape ...int) {
		bytes := 2
		for _, d := range shape {
			bytes *= d
		}
		header[name] = M{"dtype": "F16", "shape": shape, "data_offsets": []int{len(data), len(data) + bytes}}
		data = append(data, make([]byte, bytes)...)
	}
	add("model.embed_tokens_per_layer.weight", 4096, 16)
	add("model.layers.0.mlp.switch_mlp.up_proj.weight", 4, 128, 64)
	for _, p := range []string{"gate", "up", "down"} {
		add("model.layers.1.mlp."+p+"_proj.weight", 64, 64)
	}
	body := []byte(encode(header))
	file := append(binary.LittleEndian.AppendUint64(nil, uint64(len(body))), body...)
	for name, b := range map[string][]byte{"model.safetensors": append(file, data...), "config.json": []byte(`{"model_type":"qwen3","hidden_size":64,"num_hidden_layers":2}`), "tokenizer_config.json": []byte(`{"chat_template":"{{messages}}"}`)} {
		if e := os.WriteFile(join(root, name), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	v, ok := checkpointWeight(root, "custom", "", "")
	if !ok {
		t.Fatal("missing fixture")
	}
	return v
}

func TestMLXAccelerationPlan(t *testing.T) {
	v := writeMLXFixture(t, t.TempDir())
	info, _ := v.metadata()
	inv, e := inspectMLX(v, info)
	if e != nil {
		t.Fatal(e)
	}
	if inv.bytes("expert") != 65536 || inv.bytes("ple") != 131072 {
		t.Fatal(inv)
	}
	for _, f := range []string{"mlx_int8_prefill", "mlx_ane_prefill"} {
		m := M{f: true, "mlx_ple_offload": 0.75, "mlx_expert_offload": 0.5}
		p, e := inv.plan(m, v.size, 1<<30)
		if e != nil || p.Offloaded != 131072 || p.Banks["model.embed_tokens_per_layer"].Keep != 1024 || p.Banks["model.layers.0.mlp.switch_mlp.up_proj"].Keep != 2 || p.Block == 0 || p.Prefill == "" {
			t.Fatal(p, e)
		}
		quote := estimate(v, info, m)
		before := int64(num(quote, "total_bytes"))
		applyMLXEstimate(quote, M{"acceleration": p})
		if int64(num(quote, "total_bytes")) != before-p.Offloaded+p.Scratch {
			t.Fatal(quote)
		}
	}
	auto := M{"mlx_ple_offload": "auto", "mlx_expert_offload": "auto"}
	p, e := inv.plan(auto, v.size, 1<<30)
	if e != nil || p.Offloaded != 0 {
		t.Fatal(p, e)
	}
	p, e = inv.plan(auto, v.size, 1)
	if e != nil || p.Offloaded != 196608 {
		t.Fatal(p, e)
	}
	for _, bad := range []M{{"mlx_fast_verify": true}, {"mlx_int8_prefill": true, "mlx_ane_prefill": true}, {"mlx_preserve_dtype": true, "text_precision": "fp16"}, {"mlx_expert_offload": "1"}, {"mlx_ple_offload": 1.01}, {"mlx_ple_offload": -0.2}, {"mlx_fast_verify": "false"}, {"text_precision": "int4", "mlx_ple_offload": 1.0}} {
		if _, err := planMLX(v, info, bad); err == nil {
			t.Fatal(bad)
		}
	}
	if _, err := planMLX(weight{format: "adapter"}, M{}, M{"mlx_expert_offload": 0.4}); err == nil {
		t.Fatal("unsafe adapter")
	}
	if _, err := planMLX(weight{}, M{}, M{"mlx_ple_offload": 0.4}); err == nil {
		t.Fatal("missing PLE")
	}
}

func TestMLXAccelerationBoundary(t *testing.T) {
	s := testService(t)
	v := writeMLXFixture(t, join(s.root, "models", "mlx-text"))
	info, _ := v.metadata()
	draft := writeMLXFixture(t, join(s.root, "models", "draft-text"))
	flags := M{"engine": "mlx-lm", "model_path": v.path, "mlx_expert_offload": 0.5, "mlx_ple_offload": "off", "mlx_int8_prefill": true, "mlx_fast_verify": true, "spec_draft_model": draft.path, "mlx_preserve_dtype": true, "acceleration": M{"banks": "invalid"}}
	opts, d, err := s.textOptions("mlx-lm", v, info, flags)
	if err != nil || d == nil {
		t.Fatal(err)
	}
	p := opts["acceleration"].(*mlxPlan)
	if !p.Verify || p.Prefill != "int8" || p.Offloaded != 32768 || !p.Preserve {
		t.Fatal(p)
	}
	if opts, _, e := s.textOptions("transformers", v, info, flags); e != nil || opts["acceleration"] != nil {
		t.Fatal(opts, e)
	}
	portable, _, e := portableTuning(launchTuning(flags), false)
	if e != nil || portable["mlx_expert_offload"] != 0.5 || portable["mlx_fast_verify"] != true || portable["spec_draft_model"] != nil || portable["acceleration"] != nil {
		t.Fatal(portable, e)
	}
	report, e := s.mlxFeatures(httptest.NewRequest("POST", "/", nil), flags)
	if e != nil || len(report) != 5 {
		t.Fatal(report, e)
	}
	if _, e = s.mlxFeatures(httptest.NewRequest("GET", "/", nil), flags); !errors.Is(e, noAccess) {
		t.Fatal(e)
	}
	s.OwnerActive = func() bool { return false }
	if _, e = s.mlxFeatures(httptest.NewRequest("POST", "/", nil), flags); !errors.Is(e, noAccess) {
		t.Fatal(e)
	}
}

func TestMLXMalformedTensor(t *testing.T) {
	v := writeMLXFixture(t, t.TempDir())
	for _, raw := range []string{
		`{"a":{"dtype":"F16","shape":[3],"data_offsets":[0,4]}}`,
		`{"a":{"dtype":"F16","shape":[2],"data_offsets":[0,4]},"b":{"dtype":"F16","shape":[2],"data_offsets":[0,4]}}`,
		`{"a":{"dtype":"F16","shape":[2],"data_offsets":[0,12]}}`,
		`{"a":{"dtype":"F16","shape":[9223372036854775807,2],"data_offsets":[0,4]}}`,
	} {
		file := append(binary.LittleEndian.AppendUint64(nil, uint64(len(raw))), raw...)
		if err := os.WriteFile(v.parts[0], append(file, 0, 0, 0, 0), 0600); err != nil {
			t.Fatal(err)
		}
		if _, e := inspectMLX(v, M{}); !errors.Is(e, errMLXHeader) {
			t.Fatal(raw, e)
		}
	}
}

func TestMLXVerificationController(t *testing.T) {
	var in, out bytes.Buffer
	for _, target := range [][]uint32{{1, 2, 3, 4}, {1, 8, 9, 10}, {9, 2, 3, 4}} {
		in.WriteByte(3)
		binary.Write(&in, binary.LittleEndian, []uint32{1, 2, 3})
		binary.Write(&in, binary.LittleEndian, target)
	}
	in.WriteByte(17)
	serveMLXVerification(&in, &out, 4)
	if !bytes.Equal(out.Bytes(), []byte{3, 0, 0, 4, 1, 2, 1, 1, 0, 3, 2, 1}) {
		t.Fatal(out.Bytes())
	}
}

// The CPU fixture substitutes NumPy for MLX and never imports a GPU runtime.
func TestMLXWorkerCPU(t *testing.T) {
	py := os.Getenv("BQTRAIN_NUMPY_TEST_PYTHON")
	if py == "" || runtime.GOOS == "windows" {
		t.Skip("optional NumPy and pipe fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, "-IB", filepath.Join("..", "..", "scripts", "check_mlx_acceleration.py"))
	closeChild, e := attachMLXVerification(cmd, 4)
	if e != nil {
		t.Fatal(e)
	}
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	err := cmd.Start()
	closeChild()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Wait(); err != nil {
		t.Fatal(err, output.String())
	}
	t.Log(output.String())
}

func TestMLXFusedExperts(t *testing.T) {
	v := writeMLXFixture(t, t.TempDir())
	header := `{"model.layers.0.mlp.experts.gate_up_proj":{"dtype":"BF16","shape":[3,4,4],"data_offsets":[0,96]}}`
	buf := append(binary.LittleEndian.AppendUint64(nil, uint64(len(header))), header...)
	if err := os.WriteFile(v.parts[0], append(buf, make([]byte, 96)...), 0600); err != nil {
		t.Fatal(err)
	}
	for kind, prefix := range map[string]string{"gemma4_text": "experts.switch_glu", "qwen3_5_moe": "switch_mlp"} {
		inv, e := inspectMLX(v, M{"model_type": kind})
		if e != nil || inv.bytes("expert") != 96 || len(inv.banks) != 2 {
			t.Fatal(inv, e)
		}
		start := "model.layers.0.mlp." + prefix + "."
		gate := inv.banks[start+"gate_proj"].Fields["weight"]
		up := inv.banks[start+"up_proj"].Fields["weight"]
		if up.Stride != 32 || gate.Stride != 32 || up.Offset != gate.Offset+16 || up.Shape[1] != 2 {
			t.Fatal(gate, up)
		}
	}
}
