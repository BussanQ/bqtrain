//go:build !darwin

package main

func (a *App) NotificationCount(_ int) {}

func (a *App) SetMenuBar(_ bool) {}
func closeKeyWindow()            {}
