package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"time"
)

func copyImagePNG(raw []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for _, tool := range []struct {
		display, name string
		args          []string
	}{
		{"WAYLAND_DISPLAY", "wl-copy", []string{"--type", "image/png"}},
		{"DISPLAY", "xclip", []string{"-selection", "clipboard", "-t", "image/png", "-i"}},
	} {
		if os.Getenv(tool.display) == "" {
			continue
		}
		cmd := exec.CommandContext(ctx, tool.name, tool.args...)
		cmd.Stdin = bytes.NewReader(raw)
		cmd.WaitDelay = time.Second
		if cmd.Run() == nil {
			return nil
		}
	}
	return imageClipboardUnavailable
}
