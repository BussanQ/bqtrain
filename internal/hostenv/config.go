package hostenv

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	_ "github.com/mattn/go-sqlite3"
)

type Config struct {
	Python   string `json:"python"`
	Tools    bool   `json:"tools"`
	ShareHub bool   `json:"shareHub"`
	CacheDir string `json:"cacheDir"`
	LlamaDir string `json:"llamaDir"`
}

func Root() (string, error) {
	if override := os.Getenv("BQTRAIN_HOME"); override != "" {
		if !filepath.IsAbs(override) {
			return "", errors.New("BQTRAIN_HOME 必须使用绝对路径")
		}
		home, _ := os.UserHomeDir()
		dir := filepath.Clean(override)
		if dir == home || dir == filepath.Join(home, ".unsloth") || dir == filepath.Dir(dir) {
			return "", errors.New("请指定 BQTrain 专用目录")
		}
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".bqtrain"), nil
}
func Load(root string) (Config, error) {
	cfg := Config{Tools: true}
	if err := os.MkdirAll(root, 0700); err != nil {
		return cfg, err
	}
	data, err := os.ReadFile(filepath.Join(root, "config.json"))
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err = json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("配置文件读取失败，请在运行环境中重新保存设置: %w", err)
	}
	return cfg, cfg.ValidateRuntime()
}

// A previously selected interpreter can be moved or removed. It is only
// required when training, never for opening an existing GGUF workspace.
func (c Config) ValidateRuntime() error {
	if filepath.IsAbs(c.Python) {
		c.Python = ""
	}
	return c.Validate()
}
func (c Config) Validate() error {
	dirs := []string{c.LlamaDir}
	if !c.ShareHub {
		dirs = append(dirs, c.CacheDir)
	}
	for _, dir := range dirs {
		if dir != "" {
			info, err := os.Stat(dir)
			if !filepath.IsAbs(dir) || err != nil || !info.IsDir() {
				return fmt.Errorf("请选择已存在的本机目录 %s", dir)
			}
		}
	}
	if c.LlamaDir != "" {
		name := llamaBinary()
		if !executable(filepath.Join(c.LlamaDir, name)) {
			return fmt.Errorf("目录中未找到可执行的 %s", name)
		}
	}
	if c.Python != "" && (!filepath.IsAbs(c.Python) || !executable(c.Python)) {
		return errors.New("请选择可执行的 Python 解释器")
	}
	return nil
}

// Preserve a previously selected interpreter when it is temporarily missing.
// A new explicit selection still has to be an executable.
func (c Config) ValidateChange(previous Config) error {
	if c.Python == previous.Python {
		return c.ValidateRuntime()
	}
	return c.Validate()
}
func (c Config) Save(root string) error {
	previous, _ := Load(root)
	if err := c.ValidateChange(previous); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return WritePrivate(filepath.Join(root, "config.json"), data)
}

func WritePrivate(name string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".bq-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}
func executable(path string) bool {
	s, err := os.Stat(path)
	return err == nil && s.Mode().IsRegular() && (runtime.GOOS == "windows" || s.Mode()&0111 != 0)
}
func venvPython(dir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(dir, "Scripts", "python.exe")
	}
	return filepath.Join(dir, "bin", "python")
}

// InstalledPython returns the last successfully validated private environment.
// An explicit installation must not silently resolve back to BQTRAIN_PYTHON.
func InstalledPython(root string) string {
	marker, err := os.ReadFile(filepath.Join(root, "envs", "active"))
	name := strings.TrimSpace(string(marker))
	if err != nil || !strings.HasPrefix(name, "training-") || filepath.Base(name) != name {
		return ""
	}
	path := venvPython(filepath.Join(root, "envs", name))
	if !executable(path) {
		return ""
	}
	return path
}
func Candidates(root string) []string {
	list := []string{}
	add := func(path string) {
		if !executable(path) {
			return
		}
		for _, v := range list {
			if v == path {
				return
			}
		}
		list = append(list, path)
	}
	add(os.Getenv("BQTRAIN_PYTHON"))
	add(InstalledPython(root))
	return list
}
func interpreter(root string, c Config) string {
	if c.Python != "" {
		return c.Python
	}
	candidates := Candidates(root)
	if len(candidates) > 0 {
		return candidates[0]
	}
	return ""
}
func Interpreter(root string, c Config) string { return interpreter(root, c) }

// Preserve the ownership boundary of password-protected legacy workspaces.
func newWorkspace(root string) (bool, error) {
	_, dbErr := os.Stat(filepath.Join(root, "studio", "auth", "auth.db"))
	first := os.IsNotExist(dbErr)
	if dbErr == nil {
		u := url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(root, "studio", "auth", "auth.db"))}
		if db, e := sql.Open("sqlite3", u.String()+"?mode=ro"); e == nil {
			defer db.Close()
			var virgin bool
			if db.QueryRow("SELECT count(*)=1 AND min(name)='app_secrets' FROM sqlite_master WHERE type='table'").Scan(&virgin) == nil && virgin {
				first = true
			}
		}
	}
	if dbErr != nil && !first {
		return false, dbErr
	}
	return first, nil
}

func WorkspaceLocked(root string) bool {
	if key, e := os.ReadFile(filepath.Join(root, "local.key")); e == nil && len(key) > 0 {
		return false
	}
	fresh, e := newWorkspace(root)
	return e != nil || !fresh
}
