package native

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSplashFamilies(t *testing.T) {
	for _, f := range splashFamilies {
		t.Run(f.name, func(t *testing.T) {
			dir := t.TempDir()
			text := M{"hidden_size": f.width, "num_hidden_layers": f.layers, "vocab_size": f.vocab, "max_position_embeddings": f.window, "num_attention_heads": f.heads, "num_key_value_heads": f.kv, "head_dim": f.dim}
			cfg := M{"model_type": strings.TrimSuffix(f.model, "_text"), "text_config": text}
			if f.gguf == "flint" {
				text["model_type"] = "flint"
				cfg = text
			}
			if f.gguf == "inkling2_loop" {
				text["model_max_length"] = f.window
				delete(text, "max_position_embeddings")
			}
			if f.name == "Qwen4-35B-A3B" {
				text["model_type"] = "qwen4_moe_text"
			}
			if e := os.WriteFile(join(dir, "config.json"), []byte(encode(cfg)), 0600); e != nil {
				t.Fatal(e)
			}
			for _, format := range []string{"safetensors", "mlx"} {
				got, e := matchSplash(weight{path: dir, format: format}, nil)
				if e != nil || got != f {
					t.Fatal(got, e)
				}
			}
			g := M{"embedding_length": f.width, "block_count": f.layers + 1, "nextn_predict_layers": 1, "context_length": f.window, "attention.head_count": f.heads, "attention.head_count_kv": f.kv, "attention.key_length": f.dim, "loop.start": 6, "loop.end": 18, "loop.count": 3, "vocab_size": f.vocab}
			info := M{"general.architecture": f.gguf, "splash_vocab": f.vocab, "splash_dimensions": g}
			w := weight{format: "gguf", path: "/wrong/Qwen4-35B-A3B.gguf"}
			if got, e := matchSplash(w, info); e != nil || got != f {
				t.Fatal(got, e)
			}
			if f.gguf == "inkling2_loop" {
				info["general.architecture"] = "inkling2"
				g["loop.core_start"], g["loop.core_end"], g["num_loops"], g["block_count"] = 6, 18, 3, 49
				if got, e := matchSplash(w, info); e != nil || got != f {
					t.Fatal(got, e)
				}
			}
			g["attention.head_count"] = 1
			if _, e := matchSplash(w, info); e == nil {
				t.Fatal("wrong architecture accepted")
			}
		})
	}
	if p := os.Getenv("BQ_SPLASH_GGUF"); p != "" {
		m, e := splashGGUFMetadata(diskWeight(p, "", "", ""))
		if e == nil {
			e = checkSplashGGUFTokenizer(m)
		}
		if e != nil {
			t.Fatal(e)
		}
		if got, e := matchSplash(weight{format: "gguf", path: p}, m); e != nil || got != splashFamilies[0] {
			t.Fatal(got, e, m["splash_dimensions"], m["splash_vocab"])
		}
	}
}
func TestSplashDiscovery(t *testing.T) {
	for _, bad := range []string{"Splash 1.8.0", "Splash 1.9.0", "Splash 2.0.0", "Splash 1.9.1-rc", "invalid"} {
		if _, e := parseSplashVersion(bad); e == nil {
			t.Fatal(bad)
		}
	}
	if v, e := parseSplashVersion("Splash 1.10.0"); v != "1.10.0" || e != nil {
		t.Fatal(v, e)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	s := testService(t)
	t.Setenv("PATH", ".:relative:"+s.cache())
	dirs := splashLocations(home)
	if !slices.Contains(dirs, "/opt/homebrew/bin") || !slices.Contains(dirs, "/usr/local/bin") || slices.Contains(dirs, s.cache()) {
		t.Fatal(dirs)
	}
	if e := s.set("bq_runtime", M{"splash": ""}); e != nil {
		t.Fatal(e)
	}
	if env, e := s.splashEnvironment(t.Context(), true); e == nil || env["splash_auto"] != false {
		t.Fatal(env, e)
	}
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return
	}
	real, _ := filepath.EvalSymlinks(home)
	dir := join(real, ".local/bin")
	t.Setenv("PATH", dir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cli := join(dir, "splash")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\necho Splash 1.9.1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.set("bq_runtime", M{}); err != nil {
		t.Fatal(err)
	}
	if env, e := s.splashEnvironment(t.Context(), false); e != nil || env["splash_path"] != cli || env["splash_auto"] != true {
		t.Fatal(env, e)
	}
	for _, entry := range []string{cli, dir, filepath.Dir(dir)} {
		for _, mode := range []os.FileMode{0775, os.ModeSticky | 0777} {
			if err := os.Chmod(entry, mode); err != nil {
				t.Fatal(err)
			}
			if err := s.trustedSplash(cli, true); err == nil {
				t.Fatalf("trusted writable %s (%v)", entry, mode)
			}
		}
		if err := os.Chmod(entry, 0700); err != nil {
			t.Fatal(err)
		}
	}
	other := join(real, "bin")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	link := join(other, "splash")
	if err := os.Symlink(cli, link); err != nil {
		t.Fatal(err)
	}
	if s.trustedSplash(link, true) == nil || s.trustedSplash(link, false) != nil {
		t.Fatal("unexpected automatic/manual symlink policy")
	}
	if e := s.set("bq_runtime", M{"splash": join(real, "missing/splash")}); e != nil {
		t.Fatal(e)
	}
	if _, e := s.splashEnvironment(t.Context(), false); e == nil {
		t.Fatal("explicit path bypassed")
	}
	if _, e := s.db.Exec("INSERT INTO scan_folders(path,created_at) VALUES(?,datetime('now'))", dir); e != nil {
		t.Fatal(e)
	}
	if e := s.trustedSplash(cli, true); e == nil {
		t.Fatal("model folder trusted")
	}
	s.OwnerActive = func() bool { return false }
	if _, e := s.splashEnvironment(t.Context(), true); e != noAccess {
		t.Fatal(e)
	}
}

type splashTransport func(*http.Request) (*http.Response, error)

func (t splashTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func TestSplashDraftTransfers(t *testing.T) {
	for _, source := range []string{"modelscope", "huggingface"} {
		t.Run(source, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("HF_HUB_CACHE", t.TempDir())
			s := testService(t)
			f := splashFamilies[0]
			const rev = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			var buf bytes.Buffer
			tensors := M{}
			offset := 0
			for name := range draftNorms(5) {
				tensors[name] = M{"dtype": "BF16", "shape": []int{5120}, "data_offsets": []int{offset, offset + 10240}}
				offset += 10240
			}
			header := encode(tensors)
			binary.Write(&buf, binary.LittleEndian, uint64(len(header)))
			buf.WriteString(header)
			buf.Write(make([]byte, offset))
			good := `{"architectures":["DFlash2DraftModel"],"hidden_size":5120,"num_target_layers":64,"vocab_size":248320,"num_attention_heads":32,"num_key_value_heads":8,"head_dim":128,"num_hidden_layers":5,"is_causal":false,"dflash_config":{"mask_token_id":248070,"target_layer_ids":[5,19,33,47,61]}}`
			var mode, requests, weights atomic.Int32
			ms := source == "modelscope"
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if (ms && r.Header.Get("Authorization") != "") || (!ms && r.Header.Get("Authorization") != "Bearer hf_test_fixture") {
					t.Error("credential scope")
				}
				if mode.Load() == 0 {
					http.NotFound(w, r)
					return
				}
				config := good
				if mode.Load() == 1 {
					config = strings.Replace(good, "5120", "2048", 1)
				}
				files := map[string]string{"config.json": config, "model.safetensors": buf.String(), "evil.py": "no"}
				var entries []M
				for name, raw := range files {
					hash := fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
					if mode.Load() == 2 && name == "model.safetensors" {
						hash = strings.Repeat("0", 64)
					}
					entries = append(entries, M{"Path": name, "rfilename": name, "size": len(raw), "sha256": hash, "blobId": hash})
				}
				switch r.URL.Path {
				case "/" + f.repo + ".git/info/refs":
					fmt.Fprint(w, "00000038"+rev+" HEAD\x00side-band\n0000")
				case "/api/v1/models/" + f.repo + "/repo/files":
					json.NewEncoder(w).Encode(M{"Code": 200, "Data": M{"Files": entries}})
				case "/api/models/" + f.repo:
					json.NewEncoder(w).Encode(M{"sha": rev, "siblings": entries})
				default:
					name := filepath.Base(r.URL.Path)
					if !slices.Contains(f.draftFiles(), name) || !strings.Contains(r.URL.Path, "/resolve/"+rev+"/") {
						t.Error(r.URL.Path)
						http.NotFound(w, r)
						return
					}
					if name == "model.safetensors" {
						weights.Add(1)
					}
					fmt.Fprint(w, files[name])
				}
			}))
			defer mock.Close()
			if ms {
				endpoint, _ := url.Parse(mock.URL)
				transport := splashTransport(func(r *http.Request) (*http.Response, error) {
					if r.URL.Host != "www.modelscope.cn" {
						return nil, fmt.Errorf("unexpected host")
					}
					req := r.Clone(r.Context())
					req.URL.Scheme, req.URL.Host = endpoint.Scheme, endpoint.Host
					return http.DefaultTransport.RoundTrip(req)
				})
				msClient.Transport, msFilesClient.Transport = transport, transport
				defer func() { msClient.Transport, msFilesClient.Transport = nil, nil }()
			}
			for k, v := range (M{"hub_source": source, "hub_hf_endpoint": mock.URL, "bq_fallback_endpoint": "http://127.0.0.1:1"}) {
				if err := s.set(k, v); err != nil {
					t.Fatal(err)
				}
			}
			if _, e := s.token("hf_test_fixture"); e != nil {
				t.Fatal(e)
			}
			plan := s.previewDraft("id", f, weight{size: f.bytes})
			job := &loading{request: "load"}
			get := func(key string) (weight, error) { return s.acquireDraft(t.Context(), job, "id", f, key) }
			if _, e := get(""); e == nil {
				t.Fatal("unapproved transfer")
			}
			if _, e := get("stale"); e == nil || requests.Load() != 0 {
				t.Fatal("stale source")
			}
			for i := int32(0); i <= 2; i++ {
				mode.Store(i)
				if _, e := get(str(plan, "splash_download")); e == nil {
					t.Fatal("accepted invalid transfer", i)
				}
				if i < 2 && weights.Load() != 0 {
					t.Fatal("weights requested before config check")
				}
			}
			mode.Store(3)
			// Hold completion between snapshot publication and the final state.
			// Cancellation from the queue must veto continuation even on success.
			s.historyMu.Lock()
			type result struct {
				w   weight
				err error
			}
			end := make(chan result, 1)
			go func() { w, e := get(str(plan, "splash_download")); end <- result{w, e} }()
			until := time.Now().Add(5 * time.Second)
			ref := join(s.cache(), "models--"+strings.ReplaceAll(f.repo, "/", "--"), "refs/main")
			for {
				if _, err := os.Stat(ref); err == nil {
					break
				}
				if time.Now().After(until) {
					s.historyMu.Unlock()
					t.Fatal("snapshot not published")
				}
				time.Sleep(time.Millisecond)
			}
			s.mu.Lock()
			d := s.jobs[f.repo+":"+draftScope]
			cancel := M{"repo_id": f.repo, "gguf_variant": draftScope, "generation": float64(d.generation)}
			s.mu.Unlock()
			reply, err := s.transfer(httptest.NewRequest("POST", "/", nil), "hub/download/cancel", cancel)
			s.historyMu.Unlock()
			out := <-end
			if err != nil || obj(reply)["state"] != "cancelling" || d.state != "cancelled" || out.w.path != "" || out.err == nil || !strings.Contains(out.err.Error(), "已取消") {
				t.Fatal(reply, err, d.state, out)
			}
			if cached, e := s.localDraft(f, ""); e != nil || cached.path == "" {
				t.Fatal("verified cache lost on cancellation", e)
			}
			transferred := weights.Load()
			draft, e := get(str(plan, "splash_download"))
			if weights.Load() != transferred {
				t.Fatal("retry transferred verified weights again")
			}
			if e != nil || draft.path == "" {
				t.Fatal(draft, e)
			}
			if _, e := os.Stat(join(draft.path, "evil.py")); !os.IsNotExist(e) {
				t.Fatal("unrelated file downloaded")
			}
			mode.Store(0)
			before := requests.Load()
			local, e := s.localDraft(f, "")
			if e != nil || local.path != draft.path || before != requests.Load() {
				t.Fatal("cache miss", local, e)
			}
			if _, e := s.localDraft(f, t.TempDir()); e == nil {
				t.Fatal("invalid manual path fell back")
			}
			if e := os.Truncate(join(draft.path, "model.safetensors"), 12); e != nil {
				t.Fatal(e)
			}
			if local, e := s.localDraft(f, ""); e != nil || local.path != "" {
				t.Fatal("truncated cache reused", local)
			}
			s.historyMu.Lock()
			defer s.historyMu.Unlock()
			var row string
			if err := s.db.QueryRow("SELECT details FROM bq_download_history WHERE job=?", f.repo+":"+draftScope).Scan(&row); err != nil || !strings.Contains(row, "complete") || strings.Contains(row, "hf_test_fixture") {
				t.Fatal("history", err)
			}
		})
	}
}

func TestSplashDraftDedupAndCancellation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	s := testService(t)
	f := splashFamilies[0]
	var requests atomic.Int32
	started := make(chan struct{})
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(started)
		}
		<-r.Context().Done()
	}))
	defer mock.Close()
	defer mock.CloseClientConnections()
	o := modelOrigin{source: "huggingface", endpoint: mock.URL, repo: f.repo}
	d, attached, err := s.startDownload(o, f.repo, draftScope, "", "", "splash", "", "", f.draftFiles())
	if err != nil || attached {
		t.Fatal(attached, err)
	}
	defer d.cancel()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("download did not start")
	}
	other, attached, err := s.startDownload(o, f.repo, draftScope, "", "", "splash", "", "", f.draftFiles())
	if err != nil || !attached || other != d {
		t.Fatal("duplicate job", attached, err)
	}
	req := httptest.NewRequest("POST", "/", nil)
	cancel := M{"repo_id": f.repo, "gguf_variant": draftScope, "generation": float64(d.generation - 1)}
	if _, e := s.transfer(req, "hub/download/cancel", cancel); e == nil {
		t.Fatal("stale cancellation accepted")
	}
	cancel["generation"] = float64(d.generation)
	if _, e := s.transfer(req, "hub/download/cancel", cancel); e != nil {
		t.Fatal(e)
	}
	select {
	case <-d.done:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel timeout")
	}
	if d.state != "cancelled" || requests.Load() != 1 {
		t.Fatal(d.state, requests.Load())
	}
}

func TestSplashDamagedTarget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	s := testService(t)
	var requests atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.NotFound(w, r)
	}))
	defer mock.Close()
	cli := join(t.TempDir(), "splash")
	if e := os.WriteFile(cli, []byte("#!/bin/sh\necho Splash 1.9.1\n"), 0700); e != nil {
		t.Fatal(e)
	}
	for k, v := range (M{"hub_source": "huggingface", "hub_hf_endpoint": mock.URL, "bq_runtime": M{"splash": cli}}) {
		if e := s.set(k, v); e != nil {
			t.Fatal(e)
		}
	}
	f := splashFamilies[0]
	rejectWith := func(id, reason string) {
		t.Helper()
		for _, p := range []string{"inference/splash-preview", "inference/validate", "inference/estimate-memory", "inference/load"} {
			// Include a valid prior approval even if the new preview was refused.
			m := M{"engine": "splash", "model_path": id, "load_request_id": "bad", "splash_download": draftApproval(id, f.repo, "huggingface", mock.URL)}
			res, e := s.inference(nil, httptest.NewRequest("POST", "/", nil), p, m, nil)
			if e == nil || !strings.Contains(e.Error(), reason) || res != nil || requests.Load() != 0 {
				t.Fatal(p, res, e, requests.Load())
			}
		}
	}
	reject := func(id string) { t.Helper(); rejectWith(id, errSplashTarget.Error()) }
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	cfg := M{"model_type": "qwen3_5", "text_config": M{"hidden_size": f.width, "num_hidden_layers": f.layers, "vocab_size": f.vocab, "max_position_embeddings": f.window, "num_attention_heads": f.heads, "num_key_value_heads": f.kv, "head_dim": f.dim}}
	write(join(dir, "config.json"), []byte(encode(cfg)))
	var tensor bytes.Buffer
	header := `{"weights":{"dtype":"BF16","shape":[2],"data_offsets":[0,4]}}`
	binary.Write(&tensor, binary.LittleEndian, uint64(len(header)))
	tensor.WriteString(header)
	tensor.Write(make([]byte, 4))
	model := join(dir, "model.safetensors")
	for _, bad := range [][]byte{[]byte("x"), []byte("version https://git-lfs.github.com/spec/v1"), tensor.Bytes()[:tensor.Len()-1]} {
		write(model, bad)
		reject(dir)
	}
	cfg["quantization"] = M{"bits": 4, "group_size": 64}
	write(join(dir, "config.json"), []byte(encode(cfg)))
	reject(dir)
	write(model, tensor.Bytes())
	index := join(dir, "model.safetensors.index.json")
	write(index, []byte(`{"weight_map":{"absent":"model.safetensors"}}`))
	reject(dir)
	write(index, []byte(`{"weight_map":{"weights":"model.safetensors"},"metadata":{"total_size":4}}`))
	tokenizer := []byte(`{"model":{"type":"BPE","vocab":{"a":0}}}`)
	tokenizerConfig := []byte(`{"chat_template":"{{messages}}"}`)
	write(join(dir, "tokenizer.json"), tokenizer)
	write(join(dir, "tokenizer_config.json"), tokenizerConfig)
	v, info, e := s.splashTarget(dir, "")
	if e != nil || v.format != "mlx" {
		t.Fatal(v, e)
	}
	if got, e := checkSplash(v, info, M{}); e != nil || got != f {
		t.Fatal(got, e)
	}

	// A real-looking config and valid tensor spans are insufficient. Even a
	// previously approved load must fail locally without a manifest request.
	for _, tc := range []struct{ name, reason string }{
		{"missing-index", "model.safetensors.index.json"}, {"aux-only", "model.safetensors"},
		{"missing-shard", "part2.safetensors"}, {"missing-tokenizer", "tokenizer.json"},
		{"missing-config", "tokenizer_config.json"}, {"missing-template", "chat_template.jinja"},
		{"invalid-tokenizer", "tokenizer.json"}, {"mixed-tokenizer", "tokenizer_config.json"},
		{"wrong-case", "tokenizer.json"}, {"vision-only", "视觉权重"},
		{"tiktoken-other-family", "tokenizer.json"}, {"tiktoken-unverified", "Qwen4"},
		{"single", ""}, {"sharded", ""}, {"compat", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			write(join(d, "config.json"), []byte(encode(cfg)))
			switch tc.name {
			case "missing-index", "sharded", "missing-shard":
				write(join(d, "part1.safetensors"), tensor.Bytes())
				if tc.name != "missing-shard" {
					write(join(d, "part2.safetensors"), bytes.Replace(tensor.Bytes(), []byte("weights"), []byte("second2"), 1))
				}
				if tc.name != "missing-index" {
					write(join(d, "model.safetensors.index.json"), []byte(`{"weight_map":{"weights":"part1.safetensors","second2":"part2.safetensors"}}`))
				}
			case "aux-only":
				write(join(d, "mtp.safetensors"), tensor.Bytes())
			case "vision-only":
				write(join(d, "model.safetensors"), bytes.Replace(tensor.Bytes(), []byte("weights"), []byte("visual."), 1))
			default:
				write(join(d, "model.safetensors"), tensor.Bytes())
			}
			tok := d
			if tc.name == "compat" || tc.name == "mixed-tokenizer" {
				tok = join(d, "tokenizer-compat")
				if err := os.Mkdir(tok, 0700); err != nil {
					t.Fatal(err)
				}
				if tc.name == "mixed-tokenizer" {
					write(join(d, "tokenizer.json"), tokenizer)
				}
			}
			switch tc.name {
			case "missing-tokenizer":
			case "wrong-case":
				write(join(tok, "Tokenizer.json"), tokenizer)
			case "invalid-tokenizer":
				write(join(tok, "tokenizer.json"), []byte("version https://git-lfs.github.com/spec/v1"))
			case "tiktoken-other-family", "tiktoken-unverified":
				write(join(tok, "tiktoken.model"), []byte("not pinned"))
				if tc.name == "tiktoken-unverified" {
					q := splashFamilies[4]
					write(join(d, "config.json"), []byte(encode(M{"model_type": "qwen4_exp", "text_config": M{"hidden_size": q.width, "num_hidden_layers": q.layers, "vocab_size": q.vocab, "max_position_embeddings": q.window, "num_attention_heads": q.heads, "num_key_value_heads": q.kv, "head_dim": q.dim}})))
				}
			default:
				write(join(tok, "tokenizer.json"), tokenizer)
			}
			if tc.name == "missing-template" {
				write(join(tok, "tokenizer_config.json"), []byte("{}"))
			} else if tc.name != "missing-config" {
				write(join(tok, "tokenizer_config.json"), tokenizerConfig)
			}
			if tc.reason != "" {
				rejectWith(d, tc.reason)
				return
			}
			target, meta, e := s.splashTarget(d, "")
			if e != nil {
				t.Fatal(e)
			}
			if family, e := checkSplash(target, meta, M{}); e != nil || family != f || requests.Load() != 0 {
				t.Fatal(family, e, requests.Load())
			}
		})
	}

	var gg bytes.Buffer
	put := func(x any) {
		if e := binary.Write(&gg, binary.LittleEndian, x); e != nil {
			t.Fatal(e)
		}
	}
	gg.WriteString("GGUF")
	put(uint32(3))
	put(uint64(1))
	put(uint64(0))
	file := join(t.TempDir(), "target.gguf")
	write(file, gg.Bytes())
	reject(file)
	put(uint64(1))
	gg.WriteByte('w')
	put(uint32(1))
	put(uint64(32))
	put(uint32(2))
	put(uint64(0))
	gg.Write(make([]byte, (32-gg.Len()%32)%32+18))
	write(file, gg.Bytes()[:gg.Len()-1])
	reject(file)
	write(file, gg.Bytes())
	if _, e := splashGGUFMetadata(diskWeight(file, "", "", "")); e != nil {
		t.Fatal(e)
	}
	rejectWith(file, "内嵌分词器")

	// The first file of a split can contain only metadata. Validate the
	// second file as well, including data beyond its tensor directory.
	one := join(t.TempDir(), "target-00001-of-00002.gguf")
	two := join(filepath.Dir(one), "target-00002-of-00002.gguf")
	write(two, gg.Bytes())
	gg.Reset()
	gg.WriteString("GGUF")
	put(uint32(3))
	put(uint64(0))
	put(uint64(1))
	put(uint64(len("split.count")))
	gg.WriteString("split.count")
	put(uint32(2))
	put(uint16(2))
	write(one, gg.Bytes())
	if _, e := splashGGUFMetadata(diskWeight(one, "", "", "")); e != nil {
		t.Fatal(e)
	}
	rejectWith(one, "内嵌分词器")
	if e := os.Truncate(two, 64); e != nil {
		t.Fatal(e)
	}
	reject(one)
}

func TestSplashTokenizerCache(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Splash uses symlinks in a private home on macOS")
	}
	dir := t.TempDir()
	for name, data := range map[string]string{
		"tokenizer.json":        `{"model":{"type":"BPE","vocab":{"a":0}}}`,
		"tokenizer_config.json": "{}", "chat_template.jinja": "{{messages}}",
		"tokenization_qwen4.py": "not executable", "model.safetensors": "unrelated",
	} {
		if err := os.WriteFile(join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	srv := &server{splashTokenizer: dir}
	cmd, cleanup, err := srv.splashProcess(t.Context(), "/trusted/splash", []string{"serve"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	cache := join(cmd.Dir, "hub")
	if !slices.Contains(cmd.Env, "HF_HUB_CACHE="+cache) {
		t.Fatal("missing isolated tokenizer cache")
	}
	dest := join(cache, splashQwenTokenizer)
	files := splashNames(dest)
	if len(files) != 3 || checkSplashTokenizerFiles(dest, "", files) != nil {
		t.Fatal("unexpected files in private cache", files)
	}
}
