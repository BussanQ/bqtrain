package hostenv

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
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

func llamaBinary() string {
	if runtime.GOOS == "windows" {
		return "llama-server.exe"
	}
	return "llama-server"
}

func LlamaDir(root string, c Config) (string, string) {
	private := filepath.Join(root, "llama.cpp")
	if c.LlamaDir != "" && filepath.Clean(c.LlamaDir) != private {
		return c.LlamaDir, "selected"
	}
	if b, e := os.ReadFile(filepath.Join(root, "llama-active")); e == nil &&
		(installName.Match(b) || string(b) == "llama.cpp") {
		d := filepath.Join(root, string(b))
		if executable(filepath.Join(d, llamaBinary())) {
			return d, "private"
		}
	}
	if executable(filepath.Join(private, llamaBinary())) {
		return private, "private"
	}
	if p, e := exec.LookPath(llamaBinary()); e == nil && filepath.IsAbs(p) {
		return filepath.Dir(p), "system"
	}
	return "", ""
}

func CanInstallLlama(root string) bool {
	_, err := os.Lstat(filepath.Join(root, "llama.cpp"))
	if !os.IsNotExist(err) || platformAsset() == "" {
		return false
	}
	_, source := LlamaDir(root, Config{})
	return source != "private"
}

func platformAsset() string {
	return map[string]string{
		"darwin/arm64":  "macos-arm64.tar.gz",
		"darwin/amd64":  "macos-x64.tar.gz",
		"linux/arm64":   "ubuntu-arm64.tar.gz",
		"linux/amd64":   "ubuntu-x64.tar.gz",
		"windows/amd64": "win-cpu-x64.zip",
		"windows/arm64": "win-cpu-arm64.zip",
	}[runtime.GOOS+"/"+runtime.GOARCH]
}

type Release struct {
	Tag        string `json:"tag_name"`
	Notes      string `json:"body"`
	URL        string `json:"html_url"`
	Assets     []Asset
	Asset      Asset   `json:"-"`
	Companions []Asset `json:"-"`
	Backend    string  `json:"-"`
}

type Asset struct {
	Name, Digest string
	Size         int64
	URL          string `json:"browser_download_url"`
}

func Latest(ctx context.Context) (Release, error) {
	if runtime.GOOS == "darwin" && runtime.GOARCH == "amd64" {
		return LatestFor(ctx, LlamaOptimized)
	}
	return LatestFor(ctx, LlamaOfficial)
}

func InstallLlama(ctx context.Context, root string, cfg Config, log func(string)) error {
	if !CanInstallLlama(root) {
		return errors.New("独立 llama.cpp 目录已存在或本平台不受支持")
	}
	r, e := Latest(ctx)
	if e != nil {
		return e
	}
	requested := strings.TrimSpace(os.Getenv("BQTRAIN_LLAMA_CPP_BACKEND"))
	if requested == "" {
		requested = "auto"
	}
	if build, ok := ChooseLlamaBuild(r.Builds(), requested, detectedTrainingFlavor()); ok {
		r = r.WithBuild(build)
	} else if requested != "auto" && requested != "cpu" {
		return errors.New("当前版本没有所选后端的完整安装包")
	}
	return Deploy(ctx, root, r, false, log)
}

func Deploy(ctx context.Context, root string, r Release, upgrade bool, log func(string)) error {
	return DeployWithProgress(ctx, root, r, upgrade, log, nil)
}

func DeployWithProgress(
	ctx context.Context,
	root string,
	r Release,
	upgrade bool,
	log func(string),
	progress func(int64, int64),
) error {
	if !llamaReleaseTag.MatchString(r.Tag) || len(r.Companions) > 1 ||
		r.Backend != "" && !variantID.MatchString(r.Backend) {
		return errors.New("引擎安装清单无效")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	tmp, e := os.MkdirTemp(root, ".llama-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	stage := filepath.Join(tmp, "stage")
	if e = os.Mkdir(stage, 0700); e != nil {
		return e
	}
	var done int64
	for i, a := range append([]Asset{r.Asset}, r.Companions...) {
		log("下载并验证 " + a.Name)
		if e = downloadLlamaPart(ctx, tmp, stage, i, a, func(n int64) {
			if progress != nil {
				progress(done+n, r.Size())
			}
		}); e != nil {
			return e
		}
		done += a.Size
	}
	if r.Backend != "" {
		if e = WritePrivate(filepath.Join(stage, ".bq-backend"), []byte(r.Backend)); e != nil {
			return e
		}
	}
	version, e := LlamaVersion(ctx, stage)
	if e != nil {
		return fmt.Errorf("llama-server 验证失败: %w", e)
	}
	log(version)
	if e = WritePrivate(filepath.Join(stage, ".bq-version"), []byte(r.Tag)); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if !upgrade {
		if !CanInstallLlama(root) {
			return errors.New("目标目录已存在")
		}
		return os.Rename(stage, filepath.Join(root, "llama.cpp"))
	}
	// Publish only after validation. Older installations and in-use libraries stay untouched.
	name := fmt.Sprintf("llama-%s-%d", r.Tag, time.Now().UnixNano())
	if e = os.Rename(stage, filepath.Join(root, name)); e != nil {
		return e
	}
	return useLlamaInstall(root, name)
}

func LlamaVersion(ctx context.Context, dir string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, llamaBinary()), "--version")
	cmd.Dir = dir
	out, e := cmd.CombinedOutput()
	if e != nil {
		return "", e
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "version:") {
			return strings.TrimSpace(line), nil
		}
	}
	return "", errors.New("未识别的 llama-server 版本")
}

// Official tarballs contain sibling dylib aliases. Defer links until all regular
// files exist and never permit links to a different directory or a path as parent.
func extract(ctx context.Context, archive, dir string, zipped bool) error {
	budget := int64(2 << 30)
	links := map[string]string{}
	count := 0
	entry := func(name, link string, size int64, src io.Reader) error {
		count++
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if count > 4096 || size < 0 || size > budget || !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:") ||
			strings.Contains(name, "..") {
			return errors.New("不安全的安装包条目")
		}
		budget -= size
		name = filepath.Base(name)
		if link != "" {
			if filepath.Base(link) != link || !filepath.IsLocal(link) || strings.ContainsAny(link, "\\:") || link == "." {
				return errors.New("不安全的动态库链接")
			}
			links[name] = link
			return nil
		}
		f, e := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if e != nil {
			return e
		}
		_, e = io.CopyN(f, src, size)
		ce := f.Close()
		if e != nil {
			return e
		}
		return ce
	}
	if zipped {
		z, e := zip.OpenReader(archive)
		if e != nil {
			return e
		}
		defer z.Close()
		for _, f := range z.File {
			if f.FileInfo().IsDir() {
				continue
			}
			if !f.Mode().IsRegular() {
				return errors.New("不支持的 ZIP 条目")
			}
			rd, e := f.Open()
			if e != nil {
				return e
			}
			e = entry(f.Name, "", int64(f.UncompressedSize64), rd)
			rd.Close()
			if e != nil {
				return e
			}
		}
	} else {
		f, e := os.Open(archive)
		if e != nil {
			return e
		}
		defer f.Close()
		gz, e := gzip.NewReader(f)
		if e != nil {
			return e
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			a, e := tr.Next()
			if e == io.EOF {
				break
			}
			if e != nil {
				return e
			}
			switch a.Typeflag {
			case tar.TypeDir:
				continue
			case tar.TypeReg, tar.TypeSymlink:
			default:
				return errors.New("不支持的 TAR 条目")
			}
			if e = entry(a.Name, a.Linkname, a.Size, tr); e != nil {
				return e
			}
		}
	}
	for name, target := range links {
		if e := os.Symlink(target, filepath.Join(dir, name)); e != nil {
			return e
		}
	}
	for name := range links {
		if _, e := os.Stat(filepath.Join(dir, name)); e != nil {
			return e
		}
	}
	return nil
}

// GitHub's unauthenticated REST quota is shared by every client on the
// same network. The official release pages expose the same per-asset digest.
func latestPage(ctx context.Context) (Release, error) {
	const base = "https://github.com/ggml-org/llama.cpp/releases"
	page := func(path string) (string, error) {
		req, e := http.NewRequestWithContext(ctx, "GET", base+path, nil)
		if e != nil {
			return "", e
		}
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			return "", e
		}
		defer res.Body.Close()
		if res.StatusCode != 200 || res.Request.URL.Host != "github.com" {
			return "", fmt.Errorf("GitHub HTTP %d", res.StatusCode)
		}
		b, e := io.ReadAll(io.LimitReader(res.Body, 8<<20))
		return string(b), e
	}
	html, e := page("")
	if e != nil {
		return Release{}, e
	}
	match := regexp.MustCompile(`href="/ggml-org/llama\.cpp/releases/tag/(b[0-9]+)"`).FindStringSubmatch(html)
	if match == nil {
		return Release{}, errors.New("未找到官方发布版本")
	}
	tag := match[1]
	name := "llama-" + tag + "-bin-" + platformAsset()
	html, e = page("/expanded_assets/" + tag)
	if e != nil {
		return Release{}, e
	}
	digest := regexp.MustCompile(`aria-label="Copy to clipboard digest for ` + regexp.QuoteMeta(name) + `"[^>]*value="(sha256:[0-9a-f]{64})"`).
		FindStringSubmatch(html)
	if digest == nil {
		return Release{}, errors.New("未找到本平台对应的官方校验值")
	}
	return Release{
		Tag:   tag,
		URL:   base + "/tag/" + tag,
		Notes: "请在官方发布页查看变更。",
		Asset: Asset{Name: name, Digest: digest[1], URL: base + "/download/" + tag + "/" + name},
	}, nil
}

type llamaDownloadMeter struct {
	at       time.Time
	count    int64
	progress func(int64)
}

func (m *llamaDownloadMeter) Write(p []byte) (int, error) {
	m.count += int64(len(p))
	if time.Since(m.at) >= 250*time.Millisecond {
		m.at = time.Now()
		m.progress(m.count)
	}
	return len(p), nil
}
func downloadLlamaPart(ctx context.Context, tmp, stage string, index int, a Asset, progress func(int64)) error {
	if a.Size < 0 || a.Size > 1<<30 || !checksum.MatchString(a.Digest) {
		return errors.New("引擎安装清单无效")
	}
	req, e := http.NewRequestWithContext(ctx, "GET", a.URL, nil)
	if e != nil {
		return e
	}
	res, e := http.DefaultClient.Do(req)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("下载失败 HTTP %d", res.StatusCode)
	}
	archive := filepath.Join(tmp, fmt.Sprintf("archive-%d", index))
	f, e := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	h := sha256.New()
	limit := a.Size
	if limit == 0 {
		limit = 1 << 30
	}
	meter := &llamaDownloadMeter{progress: progress}
	n, e := io.Copy(io.MultiWriter(f, h, meter), io.LimitReader(res.Body, limit+1))
	closed := f.Close()
	if e != nil {
		return e
	}
	if closed != nil {
		return closed
	}
	if n > limit || a.Size > 0 && n != a.Size || fmt.Sprintf("sha256:%x", h.Sum(nil)) != a.Digest {
		return errors.New("官方安装包大小或 SHA-256 校验失败")
	}
	progress(n)
	return extract(ctx, archive, stage, strings.HasSuffix(a.Name, ".zip"))
}

func useLlamaInstall(root, name string) error {
	if !installName.MatchString(name) && name != "llama.cpp" {
		return errors.New("引擎安装清单无效")
	}
	current, src := LlamaDir(root, Config{})
	if src == "private" && filepath.Base(current) != name {
		if err := WritePrivate(filepath.Join(root, "llama-previous"), []byte(filepath.Base(current))); err != nil {
			return err
		}
	}
	return WritePrivate(filepath.Join(root, "llama-active"), []byte(name))
}

type LlamaInstall struct {
	ID      string `json:"id"`
	Tag     string `json:"tag"`
	Backend string `json:"backend"`
}

func PreviousLlama(root string) *LlamaInstall {
	v, e := os.ReadFile(filepath.Join(root, "llama-previous"))
	if e != nil || !(installName.Match(v) || string(v) == "llama.cpp") {
		return nil
	}
	dir := filepath.Join(root, string(v))
	active, kind := LlamaDir(root, Config{})
	if active == dir || kind != "private" {
		return nil
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	tag, e := os.ReadFile(filepath.Join(dir, ".bq-version"))
	if e != nil || !llamaReleaseTag.Match(tag) || !executable(filepath.Join(dir, llamaBinary())) {
		return nil
	}
	return &LlamaInstall{string(v), string(tag), LlamaBackend(dir)}
}
func RollbackLlama(ctx context.Context, root, id string) error {
	before := PreviousLlama(root)
	if before == nil || before.ID != id {
		return errors.New("没有可恢复的版本")
	}
	if _, e := LlamaVersion(ctx, filepath.Join(root, id)); e != nil {
		return fmt.Errorf("llama-server 验证失败: %w", e)
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	return useLlamaInstall(root, id)
}
