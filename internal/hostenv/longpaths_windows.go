package hostenv

import (
	"errors"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func WindowsPathState() string {
	version := windows.RtlGetVersion()
	if version.MajorVersion < 10 || version.MajorVersion == 10 && version.BuildNumber < 14393 {
		return "unsupported"
	}
	key, e := registry.OpenKey(
		registry.LOCAL_MACHINE,
		`SYSTEM\CurrentControlSet\Control\FileSystem`,
		registry.QUERY_VALUE,
	)
	if e != nil {
		return "unknown"
	}
	defer key.Close()
	v, kind, e := key.GetIntegerValue("LongPathsEnabled")
	if errors.Is(e, registry.ErrNotExist) {
		return "disabled"
	}
	if e != nil || kind != registry.DWORD {
		return "unknown"
	}
	if v == 1 {
		return "enabled"
	}
	return "disabled"
}
