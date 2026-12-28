//go:build (!darwin && !linux && !windows) || (darwin && !cgo) || (windows && !amd64 && !arm64)

package desktopctl

import "context"

func (System) Permissions(string) Status                       { return Status{Reason: ErrUnsupported.Error()} }
func (System) Windows(context.Context) ([]Window, error)       { return nil, ErrUnsupported }
func (System) Capture(context.Context, Window) ([]byte, error) { return nil, ErrUnsupported }
func (System) Perform(context.Context, Window, Event) error    { return ErrUnsupported }
func (System) Corner() bool                                    { return true }
