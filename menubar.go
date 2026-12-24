package main

import (
	"context"
	"fmt"
)

func menuPhase(s State) string {
	if s.Phase == "running" {
		if s.Config.Remote != "" {
			return "已连接远程服务"
		}
		return "本地服务运行中"
	}
	return map[string]string{"stopped": "服务已停止", "starting": "正在启动", "stopping": "正在停止", "error": "运行环境异常", "login": "等待登录", "installing": "正在安装运行时"}[s.Phase]
}

type stepCount struct {
	Step  int `json:"step"`
	Total int `json:"total_steps"`
}

func (s stepCount) summary(name string) string {
	if s.Total <= 0 {
		return name + "准备中"
	}
	return fmt.Sprintf("%s · %d / %d 步", name, s.Step, s.Total)
}

func trainingSummary(ctx context.Context, c statusReader) string {
	var llm struct {
		Training bool      `json:"is_training_running"`
		Start    string    `json:"start_request_state"`
		Details  stepCount `json:"details"`
	}
	err := c.Get(ctx, "/api/train/status", &llm)
	if err == nil {
		if llm.Training {
			return llm.Details.summary("语言模型训练")
		}
		if llm.Start == "pending" {
			return "语言模型训练准备中"
		}
	}
	var media struct {
		stepCount
		Active bool `json:"active"`
	}
	if mediaErr := c.Get(ctx, "/api/train/diffusion/status", &media); mediaErr == nil && media.Active {
		return media.stepCount.summary("媒体训练")
	}
	if err != nil {
		return "训练状态不可用"
	}
	return ""
}
