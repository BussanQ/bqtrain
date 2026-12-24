package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

type statusReader interface {
	Get(context.Context, string, any) error
}

// Read only the fields needed to distinguish live work from retained history.
type localJobStatus struct {
	Scheduled int    `json:"activeRuns"`
	Training  bool   `json:"is_training_running"`
	Start     string `json:"start_request_state"`
	// Generations return a list here and a separate count. Media jobs return a boolean.
	Active  json.RawMessage `json:"active"`
	Pending bool            `json:"pending"`
	Export  bool            `json:"is_export_active"`
	Run     struct {
		Phase string `json:"phase"`
	} `json:"run"`
	Count     int        `json:"count"`
	Downloads []struct{} `json:"downloads"`
	Jobs      []struct {
		Status string `json:"status"`
	} `json:"jobs"`
}

func (s localJobStatus) busy() bool {
	if s.Scheduled > 0 || s.Training || s.Start == "pending" || string(s.Active) == "true" || s.Pending || s.Export || s.Run.Phase == "loading" || s.Run.Phase == "exporting" || s.Count > 0 || len(s.Downloads) > 0 {
		return true
	}
	for _, job := range s.Jobs {
		switch job.Status {
		case "queued", "running", "starting":
			return true
		}
	}
	return false
}

// A single deadline bounds the whole check, even when the worker is unresponsive.
// This is called only for a local service that the desktop will actually stop.
func shutdownWarning(ctx context.Context, c statusReader) string {
	return serviceWarning(ctx, c, false)
}

func serviceWarning(ctx context.Context, c statusReader, studioOnly bool) string {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	probes := []struct {
		path, name string
		required   bool
	}{
		{"train/status", "语言模型训练", true},
		{"train/diffusion/status", "媒体训练", true},
		{"export/status", "模型导出", true},
		{"inference/active-generations", "推理", false},
		{"inference/images/queue", "图片生成", false},
		{"inference/video/queue", "视频生成", false},
		{"inference/video/restyle/progress", "视频风格转换", false},
		{"hub/active-downloads", "模型下载", false},
		{"hub/datasets/active-downloads", "数据集下载", false},
		{"scheduled-tasks/runs", "定时任务", false},
	}
	// Studio's task counter also includes queued and native work, both of
	// which survive a Python-only shutdown.
	if studioOnly {
		probes = probes[:len(probes)-1]
	}
	type result struct {
		position        int
		busy, uncertain bool
	}
	found := make(chan result, len(probes))
	for i, probe := range probes {
		go func() {
			var s localJobStatus
			err := c.Get(ctx, "/api/"+probe.path, &s)
			found <- result{i, err == nil && s.busy(), err != nil && probe.required}
		}()
	}
	busy := make([]bool, len(probes))
	uncertain := false
collect:
	for range probes {
		select {
		case r := <-found:
			busy[r.position] = r.busy
			uncertain = uncertain || r.uncertain
		case <-ctx.Done():
			uncertain = true
			break collect
		}
	}
	var labels []string
	for i, on := range busy {
		if on {
			labels = append(labels, probes[i].name)
		}
	}
	if len(labels) > 0 {
		msg := "将中断本地任务，包括" + strings.Join(labels, "、") + "。"
		if busy[0] || busy[1] {
			msg += "建议先在训练页检查保存进度。"
		}
		return msg
	}
	if uncertain {
		return "无法确认本地训练或导出状态。退出可能中断未完成的任务。"
	}
	return ""
}
