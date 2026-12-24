package studio

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	_ "github.com/mattn/go-sqlite3"
)

type Config struct {
	StudioInference bool   `json:"studioInference,omitempty"`
	Python          string `json:"python"`
	Remote          string `json:"remote"`
	Port            int    `json:"port"`
	Tools           bool   `json:"tools"`
	AutoStart       bool   `json:"autoStart"`
	ShareHub        bool   `json:"shareHub"`
	CacheDir        string `json:"cacheDir"`
	LlamaDir        string `json:"llamaDir"`
	EmbedBackend    string `json:"embedBackend"`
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
	cfg := Config{AutoStart: true, Tools: true}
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
// required on a Studio launch, never for opening an existing GGUF workspace.
func (c Config) ValidateRuntime() error {
	if !c.StudioInference && c.Remote == "" && filepath.IsAbs(c.Python) {
		c.Python = ""
	}
	return c.Validate()
}
func (c Config) Validate() error {
	if c.Port < 0 || c.Port > 65535 || c.Port > 0 && c.Port < 1024 {
		return errors.New("端口需为 1024 至 65535，填 0 自动分配")
	}
	if c.Remote != "" {
		_, err := NewClient(c.Remote)
		return err
	}
	switch c.EmbedBackend {
	case "", "auto", "sentence-transformers", "llama-server":
	default:
		return errors.New("不支持此嵌入模型后端")
	}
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
func defaultBase() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".unsloth")
}
func managed(root string) string { return filepath.Join(root, "studio", "unsloth_studio") }

// InstalledPython returns the last successfully validated private environment.
// An explicit installation must not silently resolve back to BQTRAIN_PYTHON.
func InstalledPython(root string) string {
	marker, err := os.ReadFile(filepath.Join(root, "envs", "active"))
	name := strings.TrimSpace(string(marker))
	if err != nil || !strings.HasPrefix(name, "studio-") || filepath.Base(name) != name {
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
	add(venvPython(managed(root)))
	add(venvPython(managed(defaultBase())))
	if s := os.Getenv("UNSLOTH_STUDIO_HOME"); s != "" {
		add(venvPython(filepath.Join(s, "unsloth_studio")))
	}
	if bin, err := exec.LookPath("unsloth"); err == nil {
		actual, _ := filepath.EvalSymlinks(bin)
		if actual != "" {
			add(venvPython(filepath.Dir(filepath.Dir(actual))))
		}
	}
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
func environment(root, python string, c Config) []string {
	// Never inherit a different Studio account, external bind settings or credentials.
	env := []string{}
	for _, v := range os.Environ() {
		key, _, _ := strings.Cut(v, "=")
		if key == "RAG_EMBED_BACKEND" && c.EmbedBackend != "" {
			continue
		}
		if strings.HasPrefix(key, "UNSLOTH_") || strings.HasPrefix(key, "HF_") || strings.HasPrefix(key, "HUGGINGFACE_") {
			continue
		}
		switch key {
		case "PYTHONPATH", "PYTHONHOME", "VIRTUAL_ENV", "STUDIO_HOME", "LLAMA_SERVER_PATH", "PATH", "TRANSFORMERS_CACHE", "MODELSCOPE_CACHE", "MODELSCOPE_API_TOKEN", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GITHUB_TOKEN", "GOOGLE_API_KEY", "GEMINI_API_KEY":
			continue
		}
		env = append(env, v)
	}
	paths := []string{filepath.Dir(python), os.Getenv("PATH")}
	home, _ := os.UserHomeDir()
	if runtime.GOOS != "windows" {
		paths = append(paths, filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin", "/usr/local/bin")
	}
	env = append(env,
		"PATH="+strings.Join(paths, string(os.PathListSeparator)),
		"UNSLOTH_HOME="+root,
		"UNSLOTH_STUDIO_HOME="+filepath.Join(root, "studio"),
		"UNSLOTH_STUDIO_DISABLE_PUBLIC_CHECK=1",
		"UNSLOTH_STUDIO_DOCUMENTS_HOME="+filepath.Join(root, "documents"),
		"UNSLOTH_STUDIO_SKILLS_HOME="+filepath.Join(root, "skills"),
		"HF_HOME="+filepath.Join(root, "huggingface"),
		"HF_HUB_DISABLE_TELEMETRY=1",
		"MODELSCOPE_CACHE="+filepath.Join(root, "modelscope"),
		"VIRTUAL_ENV="+filepath.Dir(filepath.Dir(python)),
	)
	if c.EmbedBackend != "" {
		env = append(env, "RAG_EMBED_BACKEND="+c.EmbedBackend)
	}
	if c.CacheDir != "" && !c.ShareHub {
		env = append(env, "HF_HUB_CACHE="+c.CacheDir)
	}
	if c.ShareHub {
		path := os.Getenv("HF_HUB_CACHE")
		if path == "" {
			path = filepath.Join(home, ".cache", "huggingface", "hub")
		}
		env = append(env, "HF_HUB_CACHE="+path)
	}
	if path, _ := LlamaDir(root, c); path != "" {
		env = append(env, "UNSLOTH_LLAMA_CPP_PATH="+path)
	}
	return env
}

// This is BQTrain's own private local installation. No access to any other
// Studio auth directory or a user's saved browser credentials.
func newWorkspace(root string) (bool, error) {
	_, dbErr := os.Stat(filepath.Join(root, "studio", "auth", "auth.db"))
	first := os.IsNotExist(dbErr)
	// A native Hub token may have created only the credential key before
	// Studio's first launch. Never initialize over an existing account.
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

// A Studio workspace with an existing account and no desktop key needs
// an interactive login. Never expose the owner database to a member.
func RequiresLogin(root string) bool {
	if key, e := os.ReadFile(filepath.Join(root, "local.key")); e == nil && len(key) > 0 {
		return false
	}
	fresh, e := newWorkspace(root)
	return e != nil || !fresh
}
func credential(root string) (string, bool, error) {
	path := filepath.Join(root, "local.key")
	data, err := os.ReadFile(path)
	first, dbErr := newWorkspace(root)
	if dbErr != nil {
		return "", false, dbErr
	}
	if err == nil {
		return string(data), first, nil
	}
	if !os.IsNotExist(err) {
		return "", false, err
	}
	if !first {
		return "", false, nil
	}
	key := make([]byte, 36)
	rand.Read(key)
	password := base64.RawURLEncoding.EncodeToString(key)
	return password, true, WritePrivate(path, []byte(password))
}
