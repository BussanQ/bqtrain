package hostenv

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

const AppVersion = "0.4.0"
const Repository = "https://github.com/BussanQ/bqtrain"

type Build struct {
	Version  string `json:"version"`
	Go       string `json:"go"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Revision string `json:"revision,omitempty"`
	Modified bool   `json:"modified"`
	When     string `json:"built,omitempty"`
}

func ApplicationBuild() Build {
	out := Build{Version: AppVersion, Go: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, opt := range info.Settings {
			switch opt.Key {
			case "vcs.revision":
				if len(opt.Value) >= 12 {
					out.Revision = opt.Value[:12]
				}
			case "vcs.modified":
				out.Modified = opt.Value == "true"
			case "vcs.time":
				out.When = opt.Value
			}
		}
	}
	return out
}

var packageStamp = regexp.MustCompile(
	`(?i)^(unsloth|unsloth_zoo|mlx|mlx_lm|mlx_vlm|torch|torchao|transformers|datasets|diffusers|bitsandbytes|peft|trl|accelerate|av)-([0-9][A-Za-z0-9._!+-]{0,60})\.dist-info$`,
)
var pythonLib = regexp.MustCompile(`^python3\.\d{1,2}t?$`)

// Read installed distribution labels only. Opening About must not execute a
// selected interpreter, import model libraries, probe a GPU or use the Hub.
func PackageVersions(python string) map[string]string {
	out := map[string]string{}
	if !filepath.IsAbs(python) {
		return out
	}
	base := filepath.Dir(python)
	if strings.EqualFold(filepath.Base(base), "scripts") || filepath.Base(base) == "bin" {
		base = filepath.Dir(base)
	}
	dirs := []string{filepath.Join(base, "Lib", "site-packages")}
	if entries, e := os.ReadDir(filepath.Join(base, "lib")); e == nil {
		for _, f := range entries {
			if f.IsDir() && pythonLib.MatchString(f.Name()) {
				dirs = append(dirs, filepath.Join(base, "lib", f.Name(), "site-packages"))
			}
		}
	}
	for _, dir := range dirs {
		entries, e := os.ReadDir(dir)
		if e != nil {
			continue
		}
		for _, f := range entries {
			if !f.IsDir() {
				continue
			}
			if m := packageStamp.FindStringSubmatch(f.Name()); m != nil {
				out[strings.ToLower(m[1])] = m[2]
			}
		}
	}
	return out
}

type ApplicationRelease struct {
	assets    []applicationAsset
	Tag       string `json:"tag"`
	Newer     bool   `json:"newer"`
	URL       string `json:"url"`
	Notes     string `json:"notes,omitempty"`
	Published string `json:"published,omitempty"`
}

var releaseTag = regexp.MustCompile(`^v?(0|[1-9]\d{0,6})\.(0|[1-9]\d{0,6})\.(0|[1-9]\d{0,6})$`)

func newerThan(tag, current string) bool {
	latest, installed := releaseTag.FindStringSubmatch(tag), releaseTag.FindStringSubmatch(current)
	if latest == nil || installed == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		a, _ := strconv.Atoi(latest[i])
		b, _ := strconv.Atoi(installed[i])
		if a != b {
			return a > b
		}
	}
	return false
}
func CurrentRelease(ctx context.Context) (ApplicationRelease, error) {
	return currentRelease(ctx, nil)
}
func currentRelease(ctx context.Context, transport http.RoundTripper) (ApplicationRelease, error) {
	empty := ApplicationRelease{URL: Repository + "/releases"}
	client := http.Client{
		Timeout:       12 * time.Second,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/BussanQ/bqtrain/releases/latest", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "BQTrain/"+AppVersion)
	res, e := client.Do(req)
	if e != nil {
		return empty, errors.New("无法连接到 GitHub 发行页")
	}
	defer res.Body.Close()
	if res.StatusCode == 404 {
		return empty, nil
	}
	if res.StatusCode != 200 {
		return empty, errors.New("暂时无法读取 BQTrain 发行信息")
	}
	var data struct {
		Tag       string             `json:"tag_name"`
		Notes     string             `json:"body"`
		Published string             `json:"published_at"`
		Draft     bool               `json:"draft"`
		Preview   bool               `json:"prerelease"`
		Assets    []applicationAsset `json:"assets"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&data) != nil || data.Draft || data.Preview ||
		!releaseTag.MatchString(data.Tag) {
		return empty, errors.New("未识别此发行版本")
	}
	note := []rune(data.Notes)
	return ApplicationRelease{
		assets:    data.Assets,
		Tag:       data.Tag,
		URL:       Repository + "/releases/tag/" + data.Tag,
		Newer:     newerThan(data.Tag, AppVersion),
		Notes:     string(note[:min(20000, len(note))]),
		Published: data.Published,
	}, nil
}
