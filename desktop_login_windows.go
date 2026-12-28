package main

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func loginItem(root string, enable bool) error {
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	const name = "BQTrainDesktop"
	key, _, e := registry.CreateKey(
		registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Run`,
		registry.SET_VALUE|registry.QUERY_VALUE,
	)
	if e != nil {
		return e
	}
	defer key.Close()
	old, _, e := key.GetStringValue(name)
	if e == nil && !strings.Contains(old, "--desktop-home=") {
		return errors.New("没有覆盖同名的自定义启动项")
	}
	if e != nil && e != registry.ErrNotExist {
		return e
	}
	if !enable {
		if e == registry.ErrNotExist {
			return nil
		}
		return key.DeleteValue(name)
	}
	return key.SetStringValue(name, windows.ComposeCommandLine([]string{exe, "--background", "--desktop-home=" + root}))
}
