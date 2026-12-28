//go:build !darwin || !cgo

package recognize

import "context"

func nativeLanguages() []string                                      { return nil }
func nativePageCount([]byte) int                                     { return 0 }
func nativeRead(context.Context, []byte, int, string) ([]Box, error) { return nil, unavailable }
