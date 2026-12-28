//go:build (!windows && !linux && !darwin) || ((windows || darwin) && !cgo)

package main

func copyImagePNG(_ []byte) error { return imageClipboardUnavailable }
