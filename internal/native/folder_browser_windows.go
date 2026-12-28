package native

import "golang.org/x/sys/windows"

func folderVolumes() []string {
	mask, _ := windows.GetLogicalDrives()
	out := []string{}
	for i := range 26 {
		if mask&(1<<i) == 0 {
			continue
		}
		path := string(rune('A'+i)) + ":\\"
		p, _ := windows.UTF16PtrFromString(path)
		switch windows.GetDriveType(p) {
		case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_RAMDISK:
			out = append(out, path)
		}
	}
	return out
}

func hiddenFolderEntry(path string) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return true
	}
	mode, err := windows.GetFileAttributes(p)
	return err == nil && mode&(windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_SYSTEM) != 0
}
