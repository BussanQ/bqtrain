package main

func menuPhase(s State) string {
	if s.Phase == "running" {
		return "本地服务运行中"
	}
	return map[string]string{"stopped": "服务已停止", "starting": "正在启动", "stopping": "正在停止", "error": "运行环境异常", "installing": "正在安装运行时"}[s.Phase]
}
