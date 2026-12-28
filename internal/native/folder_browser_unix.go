//go:build !windows

package native

func folderVolumes() []string         { return []string{"/"} }
func hiddenFolderEntry(_ string) bool { return false }
