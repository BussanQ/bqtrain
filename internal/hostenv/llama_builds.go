package hostenv

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	LlamaOfficial  = "ggml-org"
	LlamaOptimized = "unslothai"
)

var llamaReleaseTag = regexp.MustCompile(`^b[1-9][0-9]{2,9}(?:-mix-[a-f0-9]{7,40})?$`)
var installName = regexp.MustCompile(`^llama-b[1-9][0-9]{2,9}(?:-mix-[a-f0-9]{7,40})?-[0-9]{1,20}$`)
var checksum = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

var variantID = regexp.MustCompile(
	`^(?:cpu|vulkan|metal|cuda-[0-9]{2}\.[0-9]{1,2}|cuda1[23]-(?:portable|legacy|older|newer)|sycl(?:-fp(?:16|32))?|rocm-(?:[0-9]{1,2}\.[0-9]{1,2}|gfx[0-9a-fX]{3,6})|opencl-adreno|openvino-20[0-9]{2}(?:\.[0-9]{1,2}){1,2})$`,
)

type LlamaBuild struct {
	ID    string   `json:"backend"`
	Size  int64    `json:"download_size_bytes"`
	Names []string `json:"files"`
	parts []Asset
}

func (r Release) Channel() string {
	if strings.Contains(r.Tag, "-mix-") {
		return LlamaOptimized
	}
	return LlamaOfficial
}
func (r Release) Size() int64 {
	n := r.Asset.Size
	for _, a := range r.Companions {
		n += a.Size
	}
	return n
}

func releaseBase(source string) string { return "https://github.com/" + source + "/llama.cpp/releases" }
func (r Release) verifiedAssets() map[string]Asset {
	out := map[string]Asset{}
	if !llamaReleaseTag.MatchString(r.Tag) {
		return out
	}
	prefix := releaseBase(r.Channel()) + "/download/" + r.Tag + "/"
	for _, a := range r.Assets {
		if !checksum.MatchString(a.Digest) || a.Size < 1 || a.Size > 1<<30 || a.URL != prefix+a.Name ||
			filepath.Base(a.Name) != a.Name ||
			strings.ContainsAny(a.Name, "/\\?#:") {
			continue
		}
		out[a.Name] = a
	}
	return out
}

// Catalog entries are derived only from recognized upstream asset names.
// CUDA bundles from ggml-org also require a matching, verified runtime.
func (r Release) Builds() []LlamaBuild { return r.builds(runtime.GOOS, runtime.GOARCH) }
func (r Release) builds(system, arch string) []LlamaBuild {
	arch = map[string]string{"amd64": "x64", "arm64": "arm64"}[arch]
	if arch == "" || !slices.Contains([]string{"darwin", "linux", "windows"}, system) {
		return nil
	}
	assets := r.verifiedAssets()
	builds := []LlamaBuild{}
	add := func(id string, parts ...Asset) {
		if !variantID.MatchString(id) {
			return
		}
		b := LlamaBuild{ID: id, parts: parts}
		for _, part := range parts {
			if part.Name == "" {
				return
			}
			b.Names = append(b.Names, part.Name)
			b.Size += part.Size
		}
		builds = append(builds, b)
	}
	prefix := "llama-" + r.Tag + "-bin-"
	if system == "darwin" {
		id := "metal"
		if arch == "x64" {
			id = "cpu"
		}
		add(id, assets[prefix+"macos-"+arch+".tar.gz"])
		return builds
	}
	platform, extension := "ubuntu", ".tar.gz"
	if system == "windows" {
		platform, extension = "win", ".zip"
	}
	if r.Channel() == LlamaOptimized {
		base := "app-" + r.Tag + "-" + system + "-" + arch + "-"
		for name, part := range assets {
			if strings.HasPrefix(name, base) && strings.HasSuffix(name, extension) {
				add(strings.TrimSuffix(strings.TrimPrefix(name, base), extension), part)
			}
		}
	} else {
		base, suffix := prefix+platform+"-", "-"+arch+extension
		for name, part := range assets {
			if name == base+arch+extension && system == "linux" {
				add("cpu", part)
				continue
			}
			if !strings.HasPrefix(name, base) || !strings.HasSuffix(name, suffix) {
				continue
			}
			id := strings.TrimSuffix(strings.TrimPrefix(name, base), suffix)
			if strings.HasPrefix(id, "cuda-") {
				dep := "cudart-" + name
				if system == "windows" {
					dep = "cudart-llama-bin-" + platform + "-" + id + suffix
				}
				add(id, part, assets[dep])
			} else {
				add(id, part)
			}
		}
	}
	slices.SortFunc(builds, func(a, b LlamaBuild) int { return cmp.Compare(a.ID, b.ID) })
	return builds
}
func (r Release) WithBuild(b LlamaBuild) Release {
	r.Asset, r.Companions, r.Backend = b.parts[0], slices.Clone(b.parts[1:]), b.ID
	return r
}
func ChooseLlamaBuild(builds []LlamaBuild, requested, device string) (LlamaBuild, bool) {
	ids := []string{requested}
	switch requested {
	case "auto", "":
		// Choose a portable build, without running driver commands. Specific
		// CUDA releases and architecture-specific ROCm builds are selectable.
		switch device {
		case "mlx", "metal":
			ids = []string{"metal"}
		case "cuda":
			ids = []string{"cuda-12.8", "cuda-12.4", "cuda12-portable", "cuda13-portable", "cuda-", "vulkan"}
		case "rocm":
			ids = []string{"rocm-10.", "rocm-7.", "vulkan"}
		case "vulkan", "xpu":
			ids = []string{"vulkan"}
		default:
			ids = nil
		}
		ids = append(ids, "cpu", "metal")
	case "cpu":
		ids = append(ids, "metal")
	case "cuda":
		ids = []string{"cuda-", "cuda12-portable", "cuda13-portable"}
	case "rocm":
		ids = []string{"rocm-10.", "rocm-7."}
	}
	for _, id := range ids {
		for _, b := range builds {
			if id == b.ID || (strings.HasSuffix(id, "-") || strings.HasSuffix(id, ".")) && strings.HasPrefix(b.ID, id) {
				return b, true
			}
		}
	}
	return LlamaBuild{}, false
}
func LlamaBackend(dir string) string {
	if dir == "" {
		return ""
	}
	b, e := os.ReadFile(filepath.Join(dir, ".bq-backend"))
	if e == nil && len(b) <= 48 && variantID.Match(b) {
		return string(b)
	}
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		return "metal"
	}
	return ""
}
func LlamaChannel(dir string) string {
	if dir != "" {
		b, e := os.ReadFile(filepath.Join(dir, ".bq-version"))
		if e == nil && llamaReleaseTag.Match(b) && strings.Contains(string(b), "-mix-") {
			return LlamaOptimized
		}
	}
	return LlamaOfficial
}

func LatestFor(ctx context.Context, source string) (Release, error) {
	if source != LlamaOfficial && source != LlamaOptimized {
		return Release{}, errors.New("未知的 llama.cpp 发布来源")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(
		ctx,
		"GET",
		"https://api.github.com/repos/"+source+"/llama.cpp/releases?per_page=5",
		nil,
	)
	res, e := http.DefaultClient.Do(req)
	if e != nil {
		return Release{}, e
	}
	defer res.Body.Close()
	if (res.StatusCode == 403 || res.StatusCode == 429) && source == LlamaOfficial {
		return latestPage(ctx)
	}
	if res.StatusCode != 200 {
		return Release{}, fmt.Errorf("GitHub HTTP %d", res.StatusCode)
	}
	var releases []Release
	if e = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&releases); e != nil {
		return Release{}, e
	}
	for _, r := range releases {
		if r.Channel() != source || !llamaReleaseTag.MatchString(r.Tag) {
			continue
		}
		r.URL = releaseBase(source) + "/tag/" + r.Tag
		if b, ok := ChooseLlamaBuild(r.Builds(), "cpu", "cpu"); ok {
			return r.WithBuild(b), nil
		}
	}
	return Release{}, errors.New("没有适合此平台且提供 SHA-256 的官方版本")
}
