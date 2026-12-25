package native

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Check both the launcher's directory entry and the resolved Cellar path.
// Only the final bin/splash entry may be a symlink. Never follow a replaceable
// parent or accept a chain through an unrelated directory.
func safeSplashInstall(path, real string) bool {
	prefix := filepath.Dir(filepath.Dir(path))
	brew := prefix == "/opt/homebrew" || prefix == "/usr/local"
	if path != real {
		if !brew || !strings.HasPrefix(real, join(prefix, "Cellar/splash")+"/") {
			return false
		}
		link, err := os.Readlink(path)
		if err != nil || link != filepath.Clean(link) {
			return false
		}
		relative, err := filepath.Rel(filepath.Dir(path), real)
		if err != nil || (link != real && link != relative) {
			return false
		}
	}
	for _, entry := range []string{path, real} {
		for p := entry; ; p = filepath.Dir(p) {
			info, err := os.Lstat(p)
			if err != nil {
				return false
			}
			st, ok := info.Sys().(*syscall.Stat_t)
			if !ok || (st.Uid != 0 && int(st.Uid) != os.Geteuid()) {
				return false
			}
			mode := info.Mode()
			if p == entry {
				if entry != real {
					if mode&os.ModeSymlink == 0 {
						return false
					}
				} else if !mode.IsRegular() || mode.Perm()&0022 != 0 {
					return false
				}
			} else {
				if !mode.IsDir() {
					return false
				}
				// macOS wheel (0) and admin (80) may maintain Homebrew directories.
				sharedTemp := st.Uid == 0 && (p == "/private/tmp" || p == "/private/var/tmp") && mode&os.ModeSticky != 0
				brewGroup := brew && (p == prefix || strings.HasPrefix(p, prefix+"/")) && (st.Gid == 0 || st.Gid == 80)
				if !sharedTemp && (mode.Perm()&0002 != 0 || mode.Perm()&0020 != 0 && !brewGroup) {
					return false
				}
			}
			if p == "/" {
				break
			}
		}
		if path == real {
			break
		}
	}
	return true
}
