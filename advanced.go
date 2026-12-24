package main

import (
	"errors"
	"net/url"
	"strings"
)

func (a *App) OpenStudio(path string) error {
	if path == "" {
		path = "/"
	}
	u, err := url.ParseRequestURI(path)
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(path, "/") || strings.ContainsAny(u.Path, "\\\r\n") || strings.Contains(u.Path, "//") || strings.Contains(u.Path, "..") {
		return errors.New("无效的工作台链接")
	}
	switch strings.Split(strings.TrimPrefix(u.Path, "/"), "/")[0] {
	case "", "chat", "studio", "export", "settings", "characters", "assistants", "projects", "tasks", "library", "hub", "audio", "video", "images", "translate", "data-recipes", "monitor", "api-monitor", "login", "change-password":
	default:
		return errors.New("未知工作台页面")
	}
	c, err := a.connected()
	if err != nil {
		return err
	}
	return a.openAdvanced(c, path)
}
