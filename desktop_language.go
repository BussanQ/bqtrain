package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	wails "github.com/wailsapp/wails/v2/pkg/runtime"
)

// Share the web application's single translation catalog. Keep arbitrary
// filenames, message content, and user data out of the translation lookup.
//
//go:embed frontend/src/locales/en.json
var englishData []byte
var englishCatalog = sync.OnceValue(func() map[string]string {
	var entries map[string]string
	_ = json.Unmarshal(englishData, &entries)
	return entries
})

func (a *App) label(text string) string {
	if a.english.Load() {
		if v := englishCatalog()[text]; v != "" {
			return v
		}
	}
	return text
}
func (a *App) menuTitle(text string) string {
	if !a.english.Load() {
		return text
	}
	for _, prefix := range []string{"语言模型训练", "媒体训练"} {
		if tail, ok := strings.CutPrefix(text, prefix); ok {
			if tail == "准备中" {
				return a.label(prefix) + " · Preparing"
			}
			return a.label(prefix) + strings.TrimSuffix(tail, " 步")
		}
	}
	return a.label(text)
}
func (a *App) trayTitles() []string {
	labels := []string{"", "显示工作台", "新建对话", "模型库", "训练进度", "系统监控", "运行环境", "设置…", "退出 BQTrain", "转入后台"}
	for i, name := range labels {
		labels[i] = a.label(name)
	}
	return labels
}
func (a *App) SetLanguage(id string) error {
	if id != "zh-CN" && id != "en" {
		return errors.New("仅支持简体中文和英语")
	}
	a.menuUpdate.Lock()
	defer a.menuUpdate.Unlock()
	english := id == "en"
	if a.english.Swap(english) == english {
		return nil
	}
	a.mu.Lock()
	ctx := a.ctx
	a.mu.Unlock()
	if ctx != nil {
		wails.MenuSetApplicationMenu(ctx, a.menuBar())
		a.localizeTray()
	}
	return nil
}
