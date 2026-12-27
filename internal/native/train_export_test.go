package native

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
)

func TestGoTrainingExportSources(t *testing.T) {
	s := testService(t)
	base, dir := t.TempDir(), t.TempDir()
	write := func(path string, v any) {
		t.Helper()
		if e := os.WriteFile(path, []byte(encode(v)), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(join(base, "config.json"), M{"text_config": M{"num_experts": 8, "num_experts_per_tok": 2}})
	write(join(dir, "adapter_config.json"), M{"base_model_name_or_path": base})
	write(join(dir, "unsloth_decision_config.json"), M{"layout": "clef"})
	report := agentAPI(t, s, "GET", "export/moe-info?model="+url.QueryEscape(dir), nil, 200)
	if num(report, "num_experts") != 8 || num(report, "top_k") != 2 || obj(report["decision"])["adapter"] != true ||
		obj(report["decision"])["layout"] != "clef" {
		t.Fatal(report)
	}
	request := M{
		"checkpoint_path": dir,
		"op_id":           "load",
		"offload_layers":  "auto",
		"max_seq_length":  1024,
		"hf_token":        "never-persist",
	}
	agentAPI(t, s, "POST", "export/load-checkpoint", request, 200)
	if encode(s.training.loadOptions) != `{"max_seq_length":1024,"offload_layers":"auto"}` {
		t.Fatal("unexpected preflight settings")
	}
	for key, val := range (M{"max_seq_length": 2, "offload_layers": -2, "load_in_4bit": "maybe"}) {
		old := request[key]
		request[key] = val
		agentAPI(t, s, "POST", "export/load-checkpoint", request, 400)
		request[key] = old
	}
	agentAPI(t, s, "POST", "export/cleanup", M{}, 200)
	if s.training.loadOptions != nil || s.training.checkpoint != "" {
		t.Fatal("did not release preflight state")
	}
	// Only trusted built-in stages may bring additional files into an
	// embedding adapter. Never follow paths outside the exported encoder.
	write(
		join(dir, "modules.json"),
		[]M{
			{"type": "sentence_transformers.models.Transformer", "path": ""},
			{"type": "sentence_transformers.models.Dense", "path": "../1_Dense"},
		},
	)
	if _, e := copyEncoderModules(t.Context(), dir, t.TempDir()); e == nil {
		t.Fatal("accepted parent traversal")
	}
	write(
		join(dir, "modules.json"),
		[]M{
			{"type": "sentence_transformers.models.Transformer", "path": ""},
			{"type": "sentence_transformers.models.Pooling", "path": "1_Pooling"},
		},
	)
	if err := os.Symlink(base, join(dir, "1_Pooling")); err != nil {
		t.Fatal(err)
	}
	if _, e := copyEncoderModules(t.Context(), dir, t.TempDir()); e == nil {
		t.Fatal("accepted linked module")
	}
}

func TestGoTrainingCompressionOptions(t *testing.T) {
	s := testService(t)
	data := join(t.TempDir(), "examples.jsonl")
	if err := os.WriteFile(data, []byte("{\"text\":\"example\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	item := M{"kind": "merged", "compressed_method": "nvfp4", "num_calibration_samples": float64(32), "calibration_dataset": data}
	if s.validateExport(item) == nil {
		t.Fatal("accepted unselected local calibration file")
	}
	s.AllowDatasetFile(data)
	if err := s.validateExport(item); err != nil {
		t.Fatal(err)
	}
	for key, value := range (M{"kind": "gguf", "num_calibration_samples": float64(1), "install_missing_dependencies": true,
		"reap": M{}, "format_type": "4-bit (FP4)", "compressed_method": "unlisted"}) {
		old := item[key]
		item[key] = value
		if err := s.validateExport(item); err == nil {
			t.Errorf("accepted invalid %s", key)
		}
		item[key] = old
	}
	t.Setenv("BQTRAIN_COMPRESSION_PYTHON", "relative/python")
	if _, err := s.probeCompression(t.Context()); err == nil {
		t.Fatal("accepted a relative compression interpreter")
	}
}

func TestGoTrainingQuantizedAdapterInfo(t *testing.T) {
	s := testService(t)
	dir := t.TempDir()
	path := join(dir, "model")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(join(path, "adapters.safetensors"), []byte("weights"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{true, false} {
		cfg := M{"lora_parameters": M{"rank": 8}, "load_in_4bit": enabled}
		if err := os.WriteFile(join(path, "adapter_config.json"), []byte(encode(cfg)), 0600); err != nil {
			t.Fatal(err)
		}
		info := agentAPI(t, s, "GET", "export/moe-info?model="+url.QueryEscape(path), nil, 200)
		listing := agentAPI(t, s, "GET", "models/checkpoints?outputs_dir="+url.QueryEscape(dir), nil, 200)
		items := list(listing["models"])
		if info["mlx_4bit"] != enabled || len(items) != 1 || obj(items[0])["is_quantized"] != enabled {
			t.Fatal(info, listing)
		}
	}
}

func TestGoTrainingQ4NXDownload(t *testing.T) {
	s := testService(t)
	const name = "subdir/model-Q4_0.gguf"
	const repo = "fixture/quantized"
	const rev = "0123456789abcdef"
	want := []byte("GGUF random fixture data with a manifest")
	bad := append([]byte(nil), want...)
	bad[0] = 'X'
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models/" + repo:
			respond(
				w,
				200,
				M{
					"sha": rev,
					"siblings": []M{
						{
							"rfilename": name,
							"size":      len(want),
							"lfs":       M{"sha256": fmt.Sprintf("%x", sha256.Sum256(want))},
						},
						{"rfilename": "unknown.py"},
					},
				},
			)
		case "/" + repo + "/resolve/" + rev + "/" + name:
			w.Write(want)
		case "/" + repo + "/resolve/main/config.json":
			respond(w, 200, M{"num_local_experts": 16, "num_experts_per_tok": 4})
		case "/" + repo + "/resolve/" + rev + "/bad.gguf":
			w.Write(bad)
		default:
			t.Errorf("unexpected download %q", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer mock.Close()
	if err := s.set("hub_hf_endpoint", mock.URL); err != nil {
		t.Fatal(err)
	}
	report := agentAPI(t, s, "GET", "export/moe-info?model="+repo, nil, 200)
	if num(report, "num_experts") != 16 || num(report, "top_k") != 4 {
		t.Fatal(report)
	}
	dest := t.TempDir()
	if err := s.q4nxDownload(t.Context(), repo, "", dest, []string{name}); err != nil {
		t.Fatal(err)
	}
	if content := string(smallFile(join(dest, "model-Q4_0.gguf"))); content != string(want) {
		t.Fatal("wrong file")
	}
	if err := s.q4nxDownload(t.Context(), repo, "private-token", t.TempDir(), []string{name}); err == nil {
		t.Fatal("accepted credential for mirror")
	}
	meta := file{Name: "bad.gguf", Size: int64(len(want)), BlobID: fmt.Sprintf("%x", sha256.Sum256(want))}
	origin := modelOrigin{repo: repo, source: "huggingface", endpoint: mock.URL}
	if err := downloadConversionFile(t.Context(), origin, rev, meta, dest); err == nil {
		t.Fatal("accepted edited file")
	}
}
