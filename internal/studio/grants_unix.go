//go:build !windows

package studio

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// FolderGrant binds a local user-selected directory to one Studio operation.
// A different backend, an expired request or a replacement directory is refused.
func (p *Process) FolderGrant(chosen string) (string, error) {
	path, err := filepath.EvalSymlinks(chosen)
	if err != nil {
		return "", err
	}
	stat, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	fs, ok := stat.Sys().(*syscall.Stat_t)
	if !ok || !stat.IsDir() || !filepath.IsAbs(path) || len(p.folderKey) != 32 {
		return "", errors.New("目录不可用")
	}
	now := time.Now()
	nonce := make([]byte, 32)
	rand.Read(nonce)
	id := sha256.Sum256(nonce)
	enc := base64.RawURLEncoding.EncodeToString
	payload, err := json.Marshal(map[string]any{
		"version": 1, "operation": "link-documents", "canonical_path": path,
		"path_kind": "document-folder", "path_type": "directory", "source_kind": "picker",
		"token_id_hash": hex.EncodeToString(id[:]), "display_label": filepath.Base(path),
		"issued_at_ms": now.UnixMilli(), "expires_at_ms": now.Add(time.Minute).UnixMilli(),
		"nonce": enc(nonce), "device_id": fmt.Sprintf("%x", uint64(fs.Dev)), "file_id": fmt.Sprintf("%x", fs.Ino),
	})
	if err != nil {
		return "", err
	}
	msg := enc(payload)
	mac := hmac.New(sha256.New, p.folderKey)
	mac.Write([]byte(msg))
	return msg + "." + enc(mac.Sum(nil)), nil
}
