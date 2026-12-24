package studio

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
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
	if b, e := os.ReadFile(filepath.Join(root, "llama-active")); e == nil && regexp.MustCompile("^llama-b[0-9]+-[0-9]+$").Match(b) {
		d := filepath.Join(root, string(b))
		if executable(filepath.Join(d, llamaBinary())) {
			return d, "private"
		}
	}
	if executable(filepath.Join(private, llamaBinary())) {
		return private, "private"
	}
	shared := filepath.Join(defaultBase(), "llama.cpp")
	if executable(filepath.Join(shared, llamaBinary())) {
		return shared, "shared"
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
	Tag    string `json:"tag_name"`
	Notes  string `json:"body"`
	URL    string `json:"html_url"`
	Assets []Asset
	Asset  Asset
}

type Asset struct {
	Name, Digest string
	Size         int64
	URL          string `json:"browser_download_url"`
}

func Latest(ctx context.Context) (Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/ggml-org/llama.cpp/releases?per_page=5", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return Release{}, err
	}
	defer res.Body.Close()
	if res.StatusCode == 403 || res.StatusCode == 429 {
		return latestPage(ctx)
	}
	if res.StatusCode != 200 {
		return Release{}, fmt.Errorf("GitHub HTTP %d", res.StatusCode)
	}
	var releases []Release
	if err = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&releases); err != nil {
		return Release{}, err
	}
	for _, r := range releases {
		if !regexp.MustCompile("^b[0-9]+$").MatchString(r.Tag) {
			continue
		}
		for _, a := range r.Assets {
			if a.Name == "llama-"+r.Tag+"-bin-"+platformAsset() && a.URL == "https://github.com/ggml-org/llama.cpp/releases/download/"+r.Tag+"/"+a.Name && regexp.MustCompile("^sha256:[a-f0-9]{64}$").MatchString(a.Digest) && a.Size > 0 && a.Size <= 1<<30 {
				r.Asset = a
				return r, nil
			}
		}
	}
	return Release{}, errors.New("没有适合此平台且提供 SHA-256 的官方版本")
}

func InstallLlama(ctx context.Context, root string, cfg Config, log func(string)) error {
	if !CanInstallLlama(root) {
		return errors.New("独立 llama.cpp 目录已存在或本平台不受支持")
	}
	r, e := Latest(ctx)
	if e != nil {
		return e
	}
	return Deploy(ctx, root, r, false, log)
}

func Deploy(ctx context.Context, root string, r Release, upgrade bool, log func(string)) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	tmp, e := os.MkdirTemp(root, ".llama-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	a := r.Asset
	log("下载官方版本 " + a.Name)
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
	archive := filepath.Join(tmp, "archive")
	f, e := os.Create(archive)
	if e != nil {
		return e
	}
	h := sha256.New()
	limit := a.Size
	if limit == 0 {
		limit = 1 << 30
	}
	n, e := io.Copy(io.MultiWriter(f, h), io.LimitReader(res.Body, limit+1))
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if n > limit || a.Size > 0 && n != a.Size || fmt.Sprintf("sha256:%x", h.Sum(nil)) != a.Digest {
		return errors.New("官方安装包大小或 SHA-256 校验失败")
	}
	stage := filepath.Join(tmp, "stage")
	if e = os.Mkdir(stage, 0700); e != nil {
		return e
	}
	if e = extract(ctx, archive, stage, strings.HasSuffix(a.Name, ".zip")); e != nil {
		return e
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
	return WritePrivate(filepath.Join(root, "llama-active"), []byte(name))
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
		if count > 4096 || size < 0 || size > budget || !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:") || strings.Contains(name, "..") {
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
	digest := regexp.MustCompile(`aria-label="Copy to clipboard digest for ` + regexp.QuoteMeta(name) + `"[^>]*value="(sha256:[0-9a-f]{64})"`).FindStringSubmatch(html)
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
