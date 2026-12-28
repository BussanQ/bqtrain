//go:build !darwin && !windows && !linux

package main

func (a *App) NotificationCount(_ int) {}

func (a *App) SetMenuBar(_ bool) {}
func trayAvailable() bool        { return false }
func hideFromDock(_ bool)        {}
func closeKeyWindow()            {}
func (a *App) localizeTray()     {}
