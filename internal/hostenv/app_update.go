package hostenv

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Use GitHub's asset metadata from the official release, never a URL or
// checksum in a browser request. Source and service archives are distinct.
const maxApplicationArchive = 512 << 20
const maxApplicationFiles = 1 << 30

type applicationAsset struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Digest   string `json:"digest"`
	Download string `json:"browser_download_url"`
	State    string `json:"state"`
}

type ApplicationPackage struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Tag     string `json:"tag"`
	Desktop bool   `json:"desktop"`
	url     string
}

func applicationNames(desktop bool, platform, arch string) (archive, prefix, binary string) {
	osLabel := map[string]string{"darwin": "macOS", "windows": "Windows", "linux": "Linux"}[platform]
	if osLabel == "" || arch != "amd64" && arch != "arm64" {
		return
	}
	name := "bqtraind"
	if desktop {
		name = "BQTrain"
	}
	archive = name + "-" + osLabel + "-" + arch + ".zip"
	prefix = name
	binary = name + "/" + name
	if desktop && platform == "darwin" {
		prefix = "BQTrain.app"
		binary = prefix + "/Contents/MacOS/BQTrain"
	} else if platform == "windows" {
		binary += ".exe"
	}
	return
}

func (r ApplicationRelease) Package(desktop bool) *ApplicationPackage {
	if !r.Newer || !newerThan(r.Tag, AppVersion) {
		return nil
	}
	name, _, _ := applicationNames(desktop, runtime.GOOS, runtime.GOARCH)
	if name == "" {
		return nil
	}
	var selected *ApplicationPackage
	for _, a := range r.assets {
		if a.Name != name {
			continue
		}
		raw := strings.TrimPrefix(a.Digest, "sha256:")
		digest, err := hex.DecodeString(raw)
		if selected != nil || a.Size <= 0 || a.Size > maxApplicationArchive || a.State != "uploaded" ||
			a.Download != Repository+"/releases/download/"+r.Tag+"/"+name ||
			a.Digest == raw || err != nil || len(digest) != sha256.Size {
			return nil
		}
		selected = &ApplicationPackage{
			Name:    name,
			Size:    a.Size,
			SHA256:  strings.ToLower(raw),
			Tag:     r.Tag,
			Desktop: desktop,
			url:     a.Download,
		}
	}
	return selected
}

func applicationURL(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" {
		return false
	}
	switch u.Host {
	case "github.com":
		return strings.HasPrefix(u.Path, "/BussanQ/bqtrain/releases/download/")
	case "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com":
		return true
	}
	return false
}

var badApplication = errors.New("更新包与当前平台或程序不匹配，原程序保持不变")
var badDigest = errors.New("更新文件长度或 SHA-256 校验失败，原程序保持不变")

type ApplicationProgress func(phase string, done, total int64)
type updateMeter struct {
	progress    ApplicationProgress
	done, total int64
	last        time.Time
}

func (m *updateMeter) Write(p []byte) (int, error) {
	m.done += int64(len(p))
	if time.Since(m.last) > 150*time.Millisecond || m.done == m.total {
		m.progress("downloading", m.done, m.total)
		m.last = time.Now()
	}
	return len(p), nil
}

func (p ApplicationPackage) fetch(
	ctx context.Context,
	transport http.RoundTripper,
	dst io.Writer,
	report ApplicationProgress,
) error {
	name, _, _ := applicationNames(p.Desktop, runtime.GOOS, runtime.GOARCH)
	if p.Name != name || !newerThan(p.Tag, AppVersion) || p.url != Repository+"/releases/download/"+p.Tag+"/"+p.Name ||
		p.Size < 1 ||
		p.Size > maxApplicationArchive {
		return badApplication
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   20 * time.Minute,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if !applicationURL(r.URL) || len(via) > 5 {
				return badApplication
			}
			r.Header.Del("Referer")
			return nil
		},
	}
	req, e := http.NewRequestWithContext(ctx, "GET", p.url, nil)
	if e != nil || !applicationURL(req.URL) {
		return badApplication
	}
	req.Header.Set("User-Agent", "BQTrain/"+AppVersion)
	req.Header.Set("Accept-Encoding", "identity")
	res, e := client.Do(req)
	if e != nil {
		return errors.New("无法下载应用更新，请检查网络或稍后重试")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("无法下载应用更新（HTTP %d）", res.StatusCode)
	}
	if res.ContentLength >= 0 && res.ContentLength != p.Size {
		return badDigest
	}
	h := sha256.New()
	report("downloading", 0, p.Size)
	n, e := io.Copy(
		io.MultiWriter(dst, h, &updateMeter{total: p.Size, progress: report}),
		io.LimitReader(res.Body, p.Size+1),
	)
	if e != nil {
		return errors.New("写入更新包失败，请检查磁盘空间和网络连接")
	}
	if n != p.Size || hex.EncodeToString(h.Sum(nil)) != p.SHA256 {
		return badDigest
	}
	return ctx.Err()
}

// The installation lives alongside earlier versions. All file names and
// executable permissions come from the distribution format.
type ApplicationInstall struct {
	Directory  string `json:"directory"`
	Executable string `json:"executable"`
	Tag        string `json:"tag"`
	Desktop    bool   `json:"desktop"`
	files      map[string][32]byte
}

func validateApplicationBinary(r io.ReaderAt, desktop bool) error {
	info, e := buildinfo.Read(r)
	if e != nil {
		return badApplication
	}
	want := "bqtrain/cmd/bqtraind"
	if desktop {
		want = "bqtrain"
	}
	settings := map[string]string{}
	for _, v := range info.Settings {
		settings[v.Key] = v.Value
	}
	tags := strings.Split(settings["-tags"], ",")
	if info.Path != want || info.Main.Path != "bqtrain" || settings["GOOS"] != runtime.GOOS ||
		settings["GOARCH"] != runtime.GOARCH ||
		settings["CGO_ENABLED"] != "1" ||
		desktop && (!slices.Contains(tags, "production") || !slices.Contains(tags, "desktop")) {
		return badApplication
	}
	return nil
}

func applicationMember(name, prefix, binary string) bool {
	if name == binary {
		return true
	}
	if strings.HasSuffix(prefix, ".app") {
		switch strings.TrimPrefix(name, prefix+"/") {
		case "Contents/Info.plist", "Contents/Resources/iconfile.icns", "Contents/_CodeSignature/CodeResources":
			return true
		}
		return false
	}
	tail := strings.TrimPrefix(name, prefix+"/")
	return tail == "LICENSE" || tail == "README.md" || tail == "third-party.txt" ||
		prefix == "BQTrain" && tail == "BQTrain.png" ||
		path.Dir(tail) == "docs" && strings.HasSuffix(tail, ".md")
}

func extractApplication(
	ctx context.Context,
	archive *zip.Reader,
	dir *os.Root,
	desktop bool,
) (map[string][32]byte, error) {
	_, prefix, binary := applicationNames(desktop, runtime.GOOS, runtime.GOARCH)
	if len(archive.File) > 1024 {
		return nil, badApplication
	}
	seen := map[string]bool{}
	files := map[string][32]byte{}
	remaining := uint64(maxApplicationFiles)
	for _, entry := range archive.File {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		name := strings.TrimSuffix(entry.Name, "/")
		if !fs.ValidPath(name) || name == "." || entry.NonUTF8 || len(name) > 720 ||
			strings.ContainsAny(name, "\\:\x00\n\r") ||
			seen[strings.ToLower(name)] {
			return nil, badApplication
		}
		seen[strings.ToLower(name)] = true
		info := entry.FileInfo()
		if !info.IsDir() && !info.Mode().IsRegular() || entry.Mode()&os.ModeSymlink != 0 {
			return nil, badApplication
		}
		if name == "__MACOSX" || strings.HasPrefix(name, "__MACOSX/") {
			if desktop && runtime.GOOS == "darwin" {
				continue
			}
			return nil, badApplication
		}
		if name != prefix && !strings.HasPrefix(name, prefix+"/") {
			return nil, badApplication
		}
		if info.IsDir() {
			continue
		}
		if entry.UncompressedSize64 > remaining || !applicationMember(name, prefix, binary) {
			return nil, badApplication
		}
		remaining -= entry.UncompressedSize64
		local, e := filepath.Localize(name)
		if e != nil {
			return nil, badApplication
		}
		if e = dir.MkdirAll(filepath.Dir(local), 0700); e != nil {
			return nil, e
		}
		mode := fs.FileMode(0600)
		if name == binary {
			mode = 0700
		}
		src, e := entry.Open()
		if e != nil {
			return nil, badApplication
		}
		f, e := dir.OpenFile(local, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if e != nil {
			src.Close()
			return nil, e
		}
		digest := sha256.New()
		n, copyErr := io.Copy(
			io.MultiWriter(f, digest),
			io.LimitReader(&applicationReader{ctx, src}, int64(entry.UncompressedSize64)+1),
		)
		readErr := src.Close()
		syncErr := f.Sync()
		writeErr := f.Close()
		if copyErr != nil || readErr != nil || syncErr != nil || writeErr != nil || n != int64(entry.UncompressedSize64) {
			return nil, badApplication
		}
		files[local] = [32]byte(digest.Sum(nil))
	}
	if _, ok := files[filepath.FromSlash(binary)]; !ok {
		return nil, badApplication
	}
	return files, nil
}

type applicationReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *applicationReader) Read(buf []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.r.Read(buf)
}

// Verify again immediately before handoff, including any added files. A
// record on disk cannot nominate an executable or reauthorize a launch.
func (installation ApplicationInstall) Verify(ctx context.Context) error {
	_, prefix, binary := applicationNames(installation.Desktop, runtime.GOOS, runtime.GOARCH)
	if !newerThan(installation.Tag, AppVersion) || !filepath.IsAbs(installation.Directory) ||
		installation.Executable != filepath.Join(installation.Directory, binary) ||
		len(installation.files) == 0 {
		return badApplication
	}
	resolved, e := filepath.EvalSymlinks(installation.Directory)
	if e != nil || resolved != installation.Directory {
		return badApplication
	}
	root, e := os.OpenRoot(installation.Directory)
	if e != nil {
		return badApplication
	}
	defer root.Close()
	count := 0
	e = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.Type()&os.ModeSymlink != 0 {
			return badApplication
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if entry.IsDir() {
			return nil
		}
		relative := filepath.FromSlash(name)
		expected, ok := installation.files[relative]
		if !ok || !entry.Type().IsRegular() {
			return badApplication
		}
		file, err := root.Open(relative)
		if err != nil {
			return badApplication
		}
		defer file.Close()
		st, err := file.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Size() > maxApplicationFiles {
			return badApplication
		}
		h := sha256.New()
		if _, err = io.Copy(h, &applicationReader{ctx, file}); err != nil || [32]byte(h.Sum(nil)) != expected {
			return badDigest
		}
		if name == binary {
			if runtime.GOOS != "windows" && st.Mode()&0100 == 0 {
				return badApplication
			}
			if e := validateApplicationBinary(file, installation.Desktop); e != nil {
				return e
			}
		}
		count++
		return nil
	})
	if e != nil {
		return e
	}
	if count != len(installation.files) {
		return badApplication
	}
	if runtime.GOOS == "darwin" && installation.Desktop {
		verify := exec.CommandContext(
			ctx,
			"/usr/bin/codesign",
			"--verify",
			"--strict",
			"--deep",
			filepath.Join(installation.Directory, prefix),
		)
		if verify.Run() != nil {
			return errors.New("macOS 应用签名检查未通过")
		}
	}
	return nil
}

func (p ApplicationPackage) Install(
	ctx context.Context,
	root string,
	report ApplicationProgress,
) (ApplicationInstall, error) {
	return p.install(ctx, root, report, nil)
}

func (p ApplicationPackage) install(
	ctx context.Context,
	root string,
	report ApplicationProgress,
	transport http.RoundTripper,
) (ApplicationInstall, error) {
	var empty ApplicationInstall
	if report == nil {
		report = func(string, int64, int64) {}
	}
	if !filepath.IsAbs(root) || !newerThan(p.Tag, AppVersion) {
		return empty, badApplication
	}
	base, e := filepath.EvalSymlinks(root)
	if e != nil {
		return empty, e
	}
	appRoot, e := os.OpenRoot(base)
	if e != nil {
		return empty, e
	}
	defer appRoot.Close()
	if e := appRoot.Mkdir("updates", 0700); e != nil && !os.IsExist(e) {
		return empty, e
	}
	if st, e := appRoot.Lstat("updates"); e != nil || !st.IsDir() {
		return empty, errors.New("更新目录不可用")
	}
	updates, e := appRoot.OpenRoot("updates")
	if e != nil {
		return empty, e
	}
	defer updates.Close()
	name := ".preparing-" + rand.Text()
	if e = updates.Mkdir(name, 0700); e != nil {
		return empty, e
	}
	complete := false
	defer func() {
		if !complete {
			_ = updates.RemoveAll(name)
		}
	}()
	dir, e := updates.OpenRoot(name)
	if e != nil {
		return empty, e
	}
	defer dir.Close()
	f, e := dir.OpenFile("download.zip", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if e != nil {
		return empty, e
	}
	defer f.Close()
	if e = p.fetch(ctx, transport, f, report); e != nil {
		return empty, e
	}
	report("verifying", p.Size, p.Size)
	archive, e := zip.NewReader(f, p.Size)
	if e != nil {
		return empty, badApplication
	}
	files, e := extractApplication(ctx, archive, dir, p.Desktop)
	if e != nil {
		return empty, e
	}
	if e = f.Close(); e != nil {
		return empty, e
	}
	if e = dir.Remove("download.zip"); e != nil {
		return empty, e
	}
	if e = dir.Close(); e != nil {
		return empty, e
	}
	_, _, binary := applicationNames(p.Desktop, runtime.GOOS, runtime.GOARCH)
	installed := ApplicationInstall{
		Directory: filepath.Join(base, "updates", name),
		Tag:       p.Tag,
		Desktop:   p.Desktop,
		files:     files,
	}
	installed.Executable = filepath.Join(installed.Directory, binary)
	if e = installed.Verify(ctx); e != nil {
		return empty, e
	}
	report("installing", p.Size, p.Size)
	if e = ctx.Err(); e != nil {
		return empty, e
	}
	target := strings.TrimSuffix(p.Name, ".zip") + "-" + p.Tag + "-" + rand.Text()[:8]
	if e = updates.Rename(name, target); e != nil {
		return empty, e
	}
	complete = true
	installed.Directory = filepath.Join(base, "updates", target)
	installed.Executable = filepath.Join(installed.Directory, binary)
	return installed, nil
}
