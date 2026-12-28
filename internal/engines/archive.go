// Package engines manages optional inference runtimes in a workspace.
// Installation jobs create new generations. They never modify an interpreter
// provided by the user or an environment serving existing requests.
package engines

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

type archive struct {
	url, digest, strip string
	size               int64
}

var errPackage = errors.New("引擎包内容或校验值不符，已保留原版本")

type Progress func(phase string, done, total int64, detail string)
type downloadProgress struct {
	sum, total int64
	update     Progress
	last       time.Time
}

func (p *downloadProgress) Write(data []byte) (int, error) {
	p.sum += int64(len(data))
	if time.Since(p.last) > 200*time.Millisecond {
		p.last = time.Now()
		p.update("download", p.sum, p.total, "正在下载运行时")
	}
	return len(data), nil
}

var releaseClient = &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if r.URL.Scheme != "https" || len(via) > 6 || r.URL.User != nil {
		return errPackage
	}
	return nil
}}

func (a archive) install(ctx context.Context, dir string, update Progress) error {
	r, e := http.NewRequestWithContext(ctx, "GET", a.url, nil)
	if e != nil {
		return e
	}
	res, e := releaseClient.Do(r)
	if e != nil {
		return fmt.Errorf("下载引擎失败，请检查网络连接（%s）", r.URL.Host)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("下载引擎返回 HTTP %d", res.StatusCode)
	}
	maxSize := int64(128 << 20)
	if a.size > 0 {
		maxSize = a.size
	}
	if res.ContentLength > maxSize {
		return errPackage
	}
	f, e := os.CreateTemp(dir, ".download-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	defer f.Close()
	hash := sha256.New()
	progress := &downloadProgress{total: res.ContentLength, update: update}
	n, e := io.Copy(io.MultiWriter(f, hash, progress), io.LimitReader(res.Body, maxSize+1))
	if e != nil {
		return e
	}
	if n > maxSize || a.size > 0 && n != a.size || fmt.Sprintf("%x", hash.Sum(nil)) != a.digest {
		return errPackage
	}
	update("verify", n, n, "已校验 SHA-256，正在解包")
	return a.extract(ctx, dir, f, n)
}

func (a archive) extract(ctx context.Context, dir string, f *os.File, size int64) error {
	root, e := os.OpenRoot(dir)
	if e != nil {
		return e
	}
	defer root.Close()
	remaining := int64(1200 << 20)
	entries := 0
	links := map[string]string{}
	// Links are materialized last. No archive entry is ever written through
	// another entry's symlink. All writes also go through an os.Root.
	put := func(name string, mode os.FileMode, length int64, input io.Reader, target string) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if strings.HasPrefix(a.url, "https://files.pythonhosted.org/") && strings.Contains(a.url, "/espeakng_loader-") {
			if !(strings.HasPrefix(name, "espeakng_loader/espeak-ng-data/") || strings.HasPrefix(name, "espeakng_loader/libespeak-ng.") || name == "espeakng_loader/espeak-ng.dll" || strings.Contains(name, ".dist-info/")) {
				return nil
			}
		}
		if strings.HasPrefix(a.url, audioBase) {
			name = strings.TrimPrefix(name, "./")
			if !mediaFile(name) {
				return nil
			}
		}
		entries++
		name = strings.TrimSuffix(name, "/")
		if entries > 40000 || name == "" || strings.ContainsAny(name, "\\:\x00") || name != path.Clean(name) ||
			!filepath.IsLocal(name) {
			return errPackage
		}
		if a.strip != "" {
			if name == a.strip && mode.IsDir() {
				return nil
			}
			if !strings.HasPrefix(name, a.strip+"/") {
				return errPackage
			}
			name = strings.TrimPrefix(name, a.strip+"/")
		}
		if length < 0 || length > remaining || length > 512<<20 {
			return errPackage
		}
		remaining -= length
		local := filepath.FromSlash(name)
		if mode.IsDir() {
			return root.MkdirAll(local, 0700)
		}
		if e := root.MkdirAll(filepath.Dir(local), 0700); e != nil {
			return e
		}
		if mode&os.ModeSymlink != 0 {
			if target == "" || strings.ContainsAny(target, "\\:\x00") || path.IsAbs(target) ||
				!filepath.IsLocal(path.Join(path.Dir(name), target)) {
				return errPackage
			}
			links[local] = filepath.FromSlash(target)
			return nil
		}
		if !mode.IsRegular() || input == nil {
			return errPackage
		}
		perm := os.FileMode(0600)
		if mode&0111 != 0 {
			perm = 0700
		}
		out, e := root.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
		if e != nil {
			return e
		}
		n, writeErr := io.Copy(out, io.LimitReader(input, length+1))
		if e = out.Close(); e != nil {
			return e
		}
		if writeErr != nil {
			return writeErr
		}
		if n != length {
			return errPackage
		}
		return nil
	}
	if strings.HasSuffix(a.url, ".zip") || strings.HasSuffix(a.url, ".whl") {
		z, e := zip.NewReader(f, size)
		if e != nil {
			return e
		}
		for _, file := range z.File {
			in, e := file.Open()
			if e != nil {
				return e
			}
			e = put(file.Name, file.Mode(), int64(file.UncompressedSize64), in, "")
			in.Close()
			if e != nil {
				return e
			}
		}
	} else {
		if _, e = f.Seek(0, io.SeekStart); e != nil {
			return e
		}
		gz, e := gzip.NewReader(f)
		if e != nil {
			return e
		}
		defer gz.Close()
		t := tar.NewReader(gz)
		for {
			h, e := t.Next()
			if e == io.EOF {
				break
			}
			if e != nil {
				return e
			}
			// GitHub tarballs include a metadata record containing the commit ID.
			if h.Typeflag == tar.TypeXGlobalHeader {
				continue
			}
			// Headless Strata does not need ncurses. The Linux bundle's
			// terminfo database includes case-only aliases (Eterm / eterm).
			if strings.HasPrefix(a.url, strataRelease) && strings.HasPrefix(h.Name, "python/share/terminfo/") {
				continue
			}
			if h.Typeflag != tar.TypeDir && h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeSymlink {
				return errPackage
			}
			if e = put(h.Name, h.FileInfo().Mode(), h.Size, t, h.Linkname); e != nil {
				return e
			}
		}
	}
	if entries < 1 {
		return errPackage
	}
	for name, to := range links {
		if e := root.Symlink(to, name); e != nil {
			return e
		}
	}
	return ctx.Err()
}
