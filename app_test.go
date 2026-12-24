package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"bqtrain/internal/studio"
)

func TestColdNavigation(t *testing.T) {
	a := newApp(t.TempDir())
	for _, raw := range []string{"https://models/", "bqtrain://user@chat", "bqtrain://invalid", "bqtrain://chat/extra"} {
		a.deepLink(raw)
		if a.pendingPage != "" {
			t.Fatal("unexpected navigation", raw)
		}
	}
	a.deepLink("bqtrain://train?dataset=synthetic&model=bq%2Fmini&start=1&trust_remote_code=1")
	if a.pendingPage != "train" || a.pendingParams["dataset"] != "synthetic" || a.pendingParams["model"] != "bq/mini" || len(a.pendingParams) != 2 {
		t.Fatal("cold navigation should only include permitted parameters")
	}
	a.reopen([]string{"BQTrain"})
	if a.pendingPage != "train" || a.pendingParams["model"] != "bq/mini" {
		t.Fatal("relaunch must preserve the current page")
	}
	a.reopen([]string{"BQTrain", "bqtrain://settings?tab=diagnostics"})
	if a.pendingPage != "settings" || a.pendingParams["tab"] != "diagnostics" {
		t.Fatal("explicit relaunch link was ignored")
	}
}

func TestConfigPreflight(t *testing.T) {
	a := newApp(t.TempDir())
	before := a.State()
	for _, invalid := range []studio.Config{{Port: 80}, {Python: "missing"}, {Remote: "http://example.com"}, {LlamaDir: t.TempDir()}} {
		if err := a.ValidateConfig(invalid); err == nil {
			t.Fatal("accepted invalid configuration")
		}
	}
	if err := a.ValidateConfig(studio.Config{Remote: "  https://studio.example.com/ "}); err != nil {
		t.Fatal(err)
	}
	if after := a.State(); before.Config != after.Config || before.Phase != after.Phase {
		t.Fatal("validation changed the active environment")
	}
}

type probeResults map[string]string

func (p probeResults) Get(ctx context.Context, path string, dst any) error {
	raw, ok := p[path]
	if !ok {
		raw = "{}"
	}
	if raw == "timeout" {
		<-ctx.Done()
		return ctx.Err()
	}
	if raw == "unavailable" {
		return errors.New("not available")
	}
	return json.Unmarshal([]byte(raw), dst)
}

func TestShutdownWarning(t *testing.T) {
	cases := []struct {
		name      string
		responses probeResults
		want      string
	}{
		{"idle", probeResults{"/api/train/status": `{"is_training_running":false,"start_request_state":"accepted"}`, "/api/export/status": `{"run":{"phase":"success"}}`, "/api/inference/video/queue": `{"jobs":[{"status":"completed"},{"status":"failed"}]}`, "/api/inference/active-generations": `{"count":0,"active":[]}`}, ""},
		{"pending", probeResults{"/api/train/status": `{"start_request_state":"pending"}`}, "语言模型训练"},
		{"training", probeResults{"/api/train/status": `{"is_training_running":true}`}, "检查保存进度"},
		{"task", probeResults{"/api/scheduled-tasks/runs": `{"activeRuns":1}`}, "定时任务"},
		{"media and export", probeResults{"/api/train/diffusion/status": `{"active":true}`, "/api/export/status": `{"run":{"phase":"loading"}}`}, "媒体训练、模型导出"},
		{"export", probeResults{"/api/export/status": `{"is_export_active":true}`}, "模型导出"},
		{"chat and media", probeResults{"/api/inference/active-generations": `{"count":1,"active":[{}]}`, "/api/inference/video/queue": `{"jobs":[{"status":"queued"}]}`, "/api/inference/video/restyle/progress": `{"pending":true}`}, "推理、视频生成、视频风格转换"},
		{"transfer", probeResults{"/api/hub/active-downloads": `{"downloads":[{}]}`, "/api/hub/datasets/active-downloads": `{"downloads":[{}]}`}, "模型下载、数据集下载"},
		{"plugin missing", probeResults{"/api/inference/images/queue": "unavailable"}, ""},
		{"critical error", probeResults{"/api/train/status": "unavailable"}, "无法确认"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got := shutdownWarning(context.Background(), tt.responses)
			if (tt.want == "" && got != "") || !strings.Contains(got, tt.want) {
				t.Fatal(got)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := shutdownWarning(ctx, probeResults{"/api/train/status": "timeout"}); !strings.Contains(got, "无法确认") {
		t.Fatal(got)
	}
}

func TestMenuProgress(t *testing.T) {
	for _, tc := range []struct {
		v    probeResults
		want string
	}{
		{probeResults{}, ""},
		{probeResults{"/api/train/status": `{"is_training_running":true,"details":{"step":3,"total_steps":20}}`}, "语言模型训练 · 3 / 20 步"},
		{probeResults{"/api/train/status": `{"start_request_state":"pending"}`}, "语言模型训练准备中"},
		{probeResults{"/api/train/diffusion/status": `{"active":true,"step":8,"total_steps":12}`}, "媒体训练 · 8 / 12 步"},
		{probeResults{"/api/train/status": "unavailable"}, "训练状态不可用"},
	} {
		if got := trainingSummary(context.Background(), tc.v); got != tc.want {
			t.Fatalf("%q want %q", got, tc.want)
		}
	}
	if menuPhase(State{Phase: "running", Config: studio.Config{Remote: "https://studio.example.test"}}) != "已连接远程服务" {
		t.Fatal("wrong mode")
	}
}
