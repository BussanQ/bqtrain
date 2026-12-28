// Package isolate provides the bounded, per-chat process launcher used by
// BQTrain. If an OS backend is unavailable it never runs the payload directly.
package isolate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const MXCVersion = "1.3.0"
const mxcPackage = "https://registry.npmjs.org/@microsoft/mxc-sdk/-/mxc-sdk-" + MXCVersion + ".tgz"
const mxcDigest = "E8JQKWf3D5E82lvrNF6UiCyR5NDjK7jXOokg7zZWWGmDhLTHZJ1K67Xr7XKgpfWimKEn82UJDPPHqca2WWzQ2Q=="

var mxcHashes = map[string]string{
	"amd64": "99d697f3a29b16432ed6e53b339302acb554cf7750526a9815416e4311bc1bb5",
	"arm64": "328cc9bc9513a4091b0c35c630f698dd021804693589179646d6fe8d5730c912",
}
var installing sync.Mutex
var invalidInstaller = errors.New("Microsoft MXC 的版本或校验值不匹配")
var missingRuntime = errors.New("请先在沙盒设置中安装或修复 Microsoft MXC")

func runtimePath(root string) string {
	return filepath.Join(root, "tools", "mxc-"+MXCVersion+"-"+runtime.GOARCH, "wxc-exec.exe")
}

func CheckMXC(root string) (string, error) {
	exe := runtimePath(root)
	st, e := os.Lstat(exe)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 20<<20 {
		return "", missingRuntime
	}
	file, e := os.Open(exe)
	if e != nil {
		return "", e
	}
	defer file.Close()
	digest := sha256.New()
	if _, e = io.Copy(digest, io.LimitReader(file, 20<<20)); e != nil ||
		fmt.Sprintf("%x", digest.Sum(nil)) != mxcHashes[runtime.GOARCH] {
		return "", invalidInstaller
	}
	return exe, nil
}

// Use only the signed Windows executor and its license, never run npm,
// package install scripts, or extract paths supplied by the archive.
func unpackExecutor(raw []byte, arch string) (exe, license []byte, err error) {
	digest := sha512.Sum512(raw)
	if base64.StdEncoding.EncodeToString(digest[:]) != mxcDigest || mxcHashes[arch] == "" {
		return nil, nil, invalidInstaller
	}
	gz, e := gzip.NewReader(bytes.NewReader(raw))
	if e != nil {
		return nil, nil, e
	}
	defer gz.Close()
	arc := tar.NewReader(gz)
	platform := arch
	if platform == "amd64" {
		platform = "x64"
	}
	for {
		h, e := arc.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, nil, e
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		switch h.Name {
		case "package/LICENSE.md":
			license, e = io.ReadAll(io.LimitReader(arc, 1<<20))
		case "package/bin/" + platform + "/wxc-exec.exe":
			exe, e = io.ReadAll(io.LimitReader(arc, 20<<20))
		}
		if e != nil {
			return nil, nil, e
		}
	}
	if len(license) == 0 || fmt.Sprintf("%x", sha256.Sum256(exe)) != mxcHashes[arch] {
		return nil, nil, invalidInstaller
	}
	return exe, license, nil
}

func InstallMXC(ctx context.Context, root string) error {
	if runtime.GOOS != "windows" || mxcHashes[runtime.GOARCH] == "" {
		return errors.New("MXC 安装仅支持 Windows x64 和 ARM64")
	}
	if !installing.TryLock() {
		return errors.New("沙盒正在安装")
	}
	defer installing.Unlock()
	if _, e := CheckMXC(root); e == nil {
		return nil
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, mxcPackage, nil)
	client := http.Client{
		Timeout:       5 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, e := client.Do(req)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("MXC 安装包下载失败，HTTP %d", res.StatusCode)
	}
	data, e := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if e != nil {
		return e
	}
	exe, license, e := unpackExecutor(data, runtime.GOARCH)
	if e != nil {
		return e
	}
	dir := filepath.Dir(runtimePath(root))
	parent := filepath.Dir(dir)
	if e = os.MkdirAll(parent, 0700); e != nil {
		return e
	}
	if st, e := os.Lstat(parent); e != nil || !st.IsDir() {
		return invalidInstaller
	}
	stage, e := os.MkdirTemp(parent, ".install-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(stage)
	if e = os.WriteFile(filepath.Join(stage, "wxc-exec.exe"), exe, 0700); e != nil {
		return e
	}
	if e = os.WriteFile(filepath.Join(stage, "LICENSE.md"), license, 0600); e != nil {
		return e
	}
	old := stage + ".previous"
	if _, e = os.Lstat(dir); e == nil {
		if e = os.Rename(dir, old); e != nil {
			return e
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	if e = os.Rename(stage, dir); e != nil {
		_ = os.Rename(old, dir)
		return e
	}
	_, e = CheckMXC(root)
	return e
}

// MXC's stable one-shot JSON request. Only the thread scratch path is writable.
// Alternate host ACL changes are a Windows-specific, explicit owner opt-in.
func mxcRequest(id, cwd, command string, env, readable []string, opts Options) ([]byte, error) {
	if strings.ContainsRune(command, 0) || len([]rune(command)) > 32000 {
		return nil, errors.New("命令过长")
	}
	type object = map[string]any
	return json.Marshal(object{
		"version": "1.0.0", "containment": "processcontainer", "containerId": "BQTrain-" + id,
		"process": object{
			"commandLine":       command,
			"cwd":               cwd,
			"env":               env,
			"inheritDefaultEnv": false,
			"timeout":           opts.Seconds * 1000,
		},
		"telemetry":        object{"enabled": false},
		"processContainer": object{"leastPrivilege": true, "capabilities": []string{}},
		"filesystem":       object{"readwritePaths": []string{cwd}, "readonlyPaths": readable},
		"network": object{
			"egress":  object{"default": "deny"},
			"ingress": object{"default": "deny", "hostLoopback": "deny"},
		},
		"ui":        object{"disable": true, "clipboard": "none", "injection": false},
		"fallback":  object{"allowDaclMutation": opts.WindowsFallback},
		"lifecycle": object{"destroyOnExit": true, "preservePolicy": false},
	})
}
