package main

import (
	"errors"
	"sync"

	"github.com/google/uuid"
	wails "github.com/wailsapp/wails/v2/pkg/runtime"
)

type desktopNotices struct {
	sync.Mutex
	initialized, closed bool
}

func (a *App) initNotices() error {
	if a.notices.closed || a.ctx == nil {
		return errors.New("桌面通知不可用")
	}
	if a.notices.initialized {
		return nil
	}
	if err := wails.InitializeNotifications(a.ctx); err != nil {
		return err
	}
	a.notices.initialized = true
	return nil
}
func (a *App) closeNotices() {
	a.notices.Lock()
	defer a.notices.Unlock()
	a.notices.closed = true
	if a.notices.initialized {
		wails.CleanupNotifications(a.ctx)
	}
}

// Permission prompts originate from an explicit settings action. Sending a
// notice, including after a restart, must never display a permission prompt.
func (a *App) RequestNotices() (bool, error) {
	a.notices.Lock()
	defer a.notices.Unlock()
	if err := a.initNotices(); err != nil {
		return false, err
	}
	if !wails.IsNotificationAvailable(a.ctx) {
		return false, errors.New("系统通知不可用")
	}
	return wails.RequestNotificationAuthorization(a.ctx)
}
func noticeText(kind, lang string) string {
	for _, item := range [][3]string{
		{"reply", "回复已完成", "Response complete"},
		{"completed", "训练已完成", "Training complete"},
		{"failed", "训练失败，请查看训练记录", "Training failed. Check your training history."},
	} {
		if item[0] == kind {
			if lang == "en" {
				return item[2]
			}
			return item[1]
		}
	}
	return ""
}

// Never put dynamic model output, data paths, task names or error messages
// into an OS notification. The in-app activity panel links to the run.
func (a *App) NotifyActivity(kind, lang string) error {
	body := noticeText(kind, lang)
	if body == "" {
		return errors.New("未知的通知类型")
	}
	a.notices.Lock()
	defer a.notices.Unlock()
	if err := a.initNotices(); err != nil {
		return err
	}
	granted, err := wails.CheckNotificationAuthorization(a.ctx)
	if err != nil || !granted {
		return err
	}
	return wails.SendNotification(a.ctx, wails.NotificationOptions{ID: uuid.NewString(), Title: "BQTrain", Body: body})
}
