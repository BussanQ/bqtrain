package main

import (
	"strings"
	"testing"
)

func TestNotificationContent(t *testing.T) {
	for _, kind := range []string{"completed", "failed", "reply"} {
		zh, en := noticeText(kind, "zh-CN"), noticeText(kind, "en")
		if en == "" || zh == "" || en == zh || !strings.ContainsAny(zh, "完成失败") {
			t.Fatal(kind, en, zh)
		}
	}
	if noticeText("private path", "en") != "" {
		t.Fatal("arbitrary notification")
	}
}
