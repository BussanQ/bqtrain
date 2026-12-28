package hostenv

import (
	"errors"
	"os"
	"path/filepath"
)

// LockWorkspace prevents a second process from recovering the first process's
// live jobs. Keep the same inode after release so a waiting opener can't race us.
func LockWorkspace(root string) (*os.File, error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(root, ".workbench.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = lockFile(f); err != nil {
		f.Close()
		return nil, errors.New("工作区已被使用或无法加锁，请关闭另一实例或指定其他 BQTRAIN_HOME")
	}
	return f, nil
}
