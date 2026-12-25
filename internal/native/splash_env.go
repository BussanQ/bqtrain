package native

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func insideSplashDir(path, base string) bool {
	if !filepath.IsAbs(base) {
		return false
	}
	dir, err := filepath.EvalSymlinks(base)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// Do not LookPath: a GUI can have a minimal PATH, or one containing a
// checkout, a virtualenv, or ".". Only consider known installation prefixes.
func splashLocations(home string) []string {
	dirs := []string{"/opt/homebrew/bin", "/usr/local/bin"}
	if h, e := filepath.EvalSymlinks(home); e == nil {
		home = h
	}
	if filepath.IsAbs(home) {
		dirs = append(dirs, join(home, ".local/bin"), join(home, "bin"))
	}
	var ordered []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if slices.Contains(dirs, dir) && !slices.Contains(ordered, dir) {
			ordered = append(ordered, dir)
		}
	}
	for _, dir := range dirs {
		if !slices.Contains(ordered, dir) {
			ordered = append(ordered, dir)
		}
	}
	return ordered
}

func (s *Service) trustedSplash(path string, auto bool) error {
	if err := checkSplashPath(path); err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	unsafe := errors.New("Splash 路径不可信，请使用模型目录和工作目录外的独立安装")
	if auto && !safeSplashInstall(path, real) {
		return errors.New("Splash 安装路径、所有者或写入权限不安全，请检查启动器及上级目录")
	}
	cwd, _ := os.Getwd()
	if cwd != "/" && insideSplashDir(real, cwd) {
		return unsafe
	}
	for _, d := range s.caches() {
		if insideSplashDir(real, d) {
			return unsafe
		}
	}
	folders, e := s.folders()
	if e != nil {
		return unsafe
	}
	for _, f := range folders {
		if insideSplashDir(real, str(f, "path")) {
			return unsafe
		}
	}
	for d := filepath.Dir(real); d != filepath.Dir(d); d = filepath.Dir(d) {
		if _, err := os.Lstat(join(d, "config.json")); err == nil || strings.HasPrefix(filepath.Base(d), "models--") {
			return unsafe
		}
	}
	return nil
}

func (s *Service) splashEnvironment(ctx context.Context, probe bool) (M, error) {
	out := M{}
	if !s.owner() {
		return out, noAccess
	}
	cfg := obj(s.get("bq_runtime", nil))
	path, explicit := cfg["splash"].(string)
	if cfg["splash"] != nil && !explicit {
		return out, errors.New("Splash 设置无效，请手动修正或恢复自动发现")
	}
	out["splash"], out["splash_auto"] = path, !explicit
	if explicit && path == "" {
		out["splash_source"] = "已禁用"
		return out, errors.New("Splash 已禁用，可在推理与资源中恢复自动检测")
	}
	if !explicit {
		if err := splashPlatform(); err != nil {
			return out, err
		}
	}
	candidates := []string{path}
	if !explicit {
		home, _ := os.UserHomeDir()
		candidates = nil
		for _, dir := range splashLocations(home) {
			p := join(dir, "splash")
			if _, err := os.Lstat(p); !os.IsNotExist(err) {
				candidates = append(candidates, p)
			}
		}
	}
	var failure error
	for _, p := range candidates {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		source := "手动指定"
		if !explicit {
			source = "自动发现"
			if strings.HasPrefix(p, "/opt/homebrew/") || strings.HasPrefix(p, "/usr/local/") {
				source = "Homebrew / 系统目录"
			}
		}
		err := s.trustedSplash(p, !explicit)
		var version string
		if err == nil && probe {
			version, err = s.probeSplash(ctx, p, !explicit)
		}
		if err == nil || failure == nil {
			out["splash_path"], out["splash_source"] = p, source
			failure = err
		}
		if err == nil {
			if probe {
				out["splash_version"] = version
			}
			return out, nil
		}
	}
	if failure == nil {
		failure = errors.New("未发现 Splash，请安装官方 CLI 或手动指定路径")
	}
	return out, failure
}
