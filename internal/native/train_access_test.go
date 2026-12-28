package native

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTrainingAccessChecks(t *testing.T) {
	s := testService(t)
	var calls atomic.Int32
	ready := make(chan struct{})
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer bound" {
			t.Error("unexpected credentials")
		}
		meta := M{"sha": fixtureDatasetRev, "id": "org/data", "private_metadata": "do-not-disclose"}
		switch r.URL.Path {
		case "/api/models/baseline":
			meta["id"] = "org/baseline"
			meta["gated"] = "manual"
		case "/api/models/org/baseline/auth-check":
			w.WriteHeader(204)
			return
		case "/api/models/locked":
			meta["id"] = "org/private"
			meta["private"] = true
		case "/api/models/org/private/auth-check":
			http.Error(w, "do-not-disclose", 403)
			return
		case "/api/models/blocked":
			http.Error(w, "do-not-disclose", 429)
			return
		case "/api/datasets/scripts":
			meta["siblings"] = []M{
				{"rfilename": "README.md"},
				{"rfilename": "dataset.py"},
				{"rfilename": "dataset_infos.json"},
			}
		case "/api/datasets/corpus":
			meta["siblings"] = []M{{"rfilename": "tools/prepare.py"}, {"rfilename": "train.parquet"}}
		case "/api/datasets/unavailable":
			delete(meta, "sha")
		case "/api/models/slow":
			close(ready)
			<-r.Context().Done()
			return
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
			return
		}
		respond(w, 200, meta)
	}))
	defer fixture.Close()
	for _, key := range []string{"hub_hf_endpoint", "bq_hf_token_endpoint"} {
		if err := s.set(key, fixture.URL); err != nil {
			t.Fatal(err)
		}
	}
	if _, e := s.token("bound"); e != nil {
		t.Fatal(e)
	}
	res := agentAPI(t, s, "POST", "train/verify-sources", M{"model": "baseline", "dataset": "corpus"}, 200)
	if obj(res["model"])["id"] != "org/baseline" || obj(res["model"])["restricted"] != true ||
		obj(res["dataset"])["revision"] != fixtureDatasetRev ||
		strings.Contains(encode(res), "do-not-disclose") ||
		calls.Load() != 3 {
		t.Fatal(res, calls.Load())
	}
	for _, tc := range []struct{ model, data, match string }{
		{"locked", "", "读取权限"}, {"blocked", "", "频繁"}, {"", "scripts", "旧版加载脚本"}, {"", "unavailable", "完整"}, {"baseline", "../bad", "无效"},
	} {
		_, _, err := s.verifyTrainingAccess(httptest.NewRequest("POST", "/", nil), tc.model, tc.data)
		if err == nil || !strings.Contains(err.Error(), tc.match) || strings.Contains(err.Error(), "do-not-disclose") {
			t.Errorf("%+v %v", tc, err)
		}
	}
	m := M{"verify_hub_sources": true, "model_name": "baseline", "hf_dataset": "corpus"}
	if e := s.verifyTrainingRequest(t.Context(), m); e != nil {
		t.Fatal(e)
	}
	if m["model_name"] != "org/baseline" || m["hf_dataset"] != "org/data" ||
		m["_verified_dataset_revision"] != fixtureDatasetRev ||
		m["_verified_hub"] == nil {
		t.Fatal(m)
	}
	if raw := encode(safeTrainingConfig(m)); strings.Contains(raw, "_verified_") ||
		strings.Contains(raw, "verify_hub_sources") ||
		strings.Contains(raw, "bound") {
		t.Fatal(raw)
	}
	before := calls.Load()
	for _, local := range []M{
		{"model_local_path": t.TempDir(), "model_name": "baseline", "hf_dataset": "corpus", "dataset_local_path": t.TempDir()},
		{"model_name": t.TempDir(), "local_datasets": []any{"test.jsonl"}},
		{"model_name": "baseline", "trust_remote_code": true},
	} {
		local["verify_hub_sources"] = true
		if e := s.verifyTrainingRequest(t.Context(), local); e != nil {
			t.Fatal(e)
		}
	}
	if calls.Load() != before {
		t.Fatal("local selection caused an online check")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.verifyTrainingRequest(ctx, M{"model_name": "slow", "verify_hub_sources": true}) }()
	select {
	case <-ready:
		cancel()
	case <-ctx.Done():
		t.Fatal("preflight did not start")
	}
	if e := <-done; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestTrainingAccessBeforeWorker(t *testing.T) {
	s, m := trainingFixture(t)
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "forbidden", 403)
	}))
	defer fixture.Close()
	if e := s.set("hub_hf_endpoint", fixture.URL); e != nil {
		t.Fatal(e)
	}
	m["verify_hub_sources"] = true
	m["model_name"] = "private/gated"
	m["max_steps"] = 4.0
	m["local_datasets"] = []any{m["local_datasets"].([]string)[0]}
	delete(m, "hf_token")
	delete(m, "model_local_path")
	if _, e := s.startTraining(t.Context(), 0, m); e == nil || !strings.Contains(e.Error(), "模型访问检查失败") {
		t.Fatal(e)
	}
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM bq_train_runs").Scan(&count); err != nil || count != 0 ||
		s.trainingBusy() {
		t.Fatal(count, err)
	}
}
