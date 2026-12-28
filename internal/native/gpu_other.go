//go:build !darwin || !arm64 || !cgo

package native

func readAppleGPU() appleCounters { return appleCounters{-1, -1, -1, -1} }
