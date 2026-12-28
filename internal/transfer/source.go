// Package transfer reads local conversation exports without invoking the
// source application, traversing symlinks, or loading its executable code.
package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"
)

type Object = map[string]any

type Source struct {
	Key          string `json:"id"`
	Name         string `json:"name"`
	Instructions string `json:"instructions,omitempty"`
	Connectors   bool   `json:"connectors"`
}

var Sources = []Source{
	{"claude", "Claude Code", "CLAUDE.md", true},
	{"codex", "Codex", "AGENTS.md", true},
	{"cursor", "Cursor", "", true},
	{"dsh", "DeepSeek Harness", "AGENTS.md", false},
	{"gemini", "Gemini CLI", "GEMINI.md", true},
	{"hermes", "Hermes", "SOUL.md", true},
	{"jan", "Jan", "", false},
	{"lmstudio", "LM Studio", "", true},
	{"ollama", "Ollama", "", false},
	{"opencode", "OpenCode", "AGENTS.md", true},
	{"pi", "Pi", "AGENTS.md", false},
	{"legacy", "旧工作区备份", "", false},
}

func Lookup(key string) (Source, error) {
	for _, s := range Sources {
		if s.Key == key {
			return s, nil
		}
	}
	return Source{}, errors.New("不支持的历史来源")
}
func envDir(key, otherwise string) string {
	if v := os.Getenv(key); filepath.IsAbs(v) {
		return filepath.Clean(v)
	}
	return otherwise
}
func (s Source) Locations(home string) []string {
	join := filepath.Join
	config := envDir("XDG_CONFIG_HOME", join(home, ".config"))
	data := envDir("XDG_DATA_HOME", join(home, ".local", "share"))
	local := envDir("LOCALAPPDATA", join(home, "AppData", "Local"))
	if runtime.GOOS == "darwin" {
		config = join(home, "Library", "Application Support")
	} else if runtime.GOOS == "windows" {
		config = envDir("APPDATA", join(home, "AppData", "Roaming"))
	}
	switch s.Key {
	case "claude":
		return []string{envDir("CLAUDE_CONFIG_DIR", join(home, ".claude"))}
	case "codex":
		return []string{envDir("CODEX_HOME", join(home, ".codex"))}
	case "cursor":
		return []string{join(home, ".cursor")}
	case "dsh":
		return []string{envDir("DSH_HOME", join(home, ".dsh"))}
	case "gemini":
		return []string{join(envDir("GEMINI_CLI_HOME", home), ".gemini")}
	case "hermes":
		paths := []string{envDir("HERMES_HOME", join(home, ".hermes"))}
		if runtime.GOOS == "windows" {
			paths = append(paths, join(local, "hermes"))
		}
		return paths
	case "jan":
		dir := join(config, "Jan")
		if runtime.GOOS == "linux" {
			dir = join(data, "Jan")
		}
		return []string{envDir("JAN_DATA_FOLDER", join(dir, "data")), dir, join(home, "jan")}
	case "lmstudio":
		return []string{join(home, ".lmstudio"), join(home, ".cache", "lm-studio")}
	case "ollama":
		paths := []string{join(home, ".ollama")}
		if runtime.GOOS == "darwin" {
			paths = append(paths, join(config, "Ollama"))
		} else if runtime.GOOS == "windows" {
			paths = append(paths, join(local, "Ollama"))
		}
		return paths
	case "opencode":
		return []string{join(data, "opencode")}
	case "pi":
		return []string{envDir("PI_CODING_AGENT_DIR", join(home, ".pi", "agent"))}
	}
	return nil
}
func (s Source) baseDirs() []string {
	switch s.Key {
	case "claude", "cursor":
		return []string{"projects"}
	case "codex":
		return []string{"sessions", "archived_sessions"}
	case "dsh", "pi":
		return []string{"sessions"}
	case "gemini":
		return []string{"tmp"}
	case "jan":
		return []string{"threads"}
	case "lmstudio":
		return []string{"conversations"}
	case "hermes":
		return []string{"state.db", "profiles"}
	case "ollama":
		return []string{"db.sqlite"}
	case "opencode":
		return []string{"."}
	case "legacy":
		return []string{"studio.db", "bqtrain.db", "workspace/bqtrain.db"}
	}
	return nil
}
func (s Source) accepts(name string) bool {
	path := filepath.ToSlash(name)
	base := filepath.Base(name)
	switch s.Key {
	case "claude":
		return strings.HasSuffix(base, ".jsonl") && !strings.Contains(path, "/subagents/")
	case "codex":
		return strings.HasPrefix(base, "rollout-") &&
			(strings.HasSuffix(base, ".jsonl") || strings.HasSuffix(base, ".jsonl.zst"))
	case "cursor":
		return strings.Contains("/"+path, "/agent-transcripts/") &&
			(strings.HasSuffix(base, ".jsonl") || strings.HasSuffix(base, ".txt"))
	case "dsh":
		return strings.HasPrefix(base, "session") &&
			(strings.HasSuffix(base, ".jsonl") || strings.HasSuffix(base, ".jsonl.zstd"))
	case "gemini":
		return strings.Contains(path, "/chats/") && strings.HasPrefix(base, "session-") &&
			(strings.HasSuffix(base, ".json") || strings.HasSuffix(base, ".jsonl"))
	case "pi":
		return strings.HasSuffix(base, ".jsonl")
	case "jan":
		return base == "messages.jsonl"
	case "lmstudio":
		return strings.HasSuffix(base, ".conversation.json")
	case "ollama":
		return base == "db.sqlite"
	case "opencode":
		return !strings.Contains(path, "/") && strings.HasPrefix(base, "opencode") && strings.HasSuffix(base, ".db")
	case "hermes":
		return base == "state.db"
	case "legacy":
		return base == "studio.db" || base == "bqtrain.db"
	}
	return false
}

type Message struct {
	ID     string   `json:"id"`
	Parent string   `json:"parent,omitempty"`
	Role   string   `json:"role"`
	At     int64    `json:"at"`
	Parts  []Object `json:"parts"`
}
type Thread struct {
	ID       string    `json:"id"`
	Group    string    `json:"project"`
	Title    string    `json:"title"`
	Model    string    `json:"model,omitempty"`
	Updated  int64     `json:"updated"`
	Count    int       `json:"count"`
	Archived bool      `json:"archived"`
	Revision string    `json:"revision"`
	Messages []Message `json:"-"`
}
type Project struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Count        int    `json:"count"`
	Instructions string `json:"instructions,omitempty"`
}
type Index struct {
	Source       Source    `json:"source"`
	Root         string    `json:"root"`
	Revision     string    `json:"revision"`
	Projects     []Project `json:"projects"`
	Threads      []Thread  `json:"threads"`
	Instructions string    `json:"instructions,omitempty"`
	Warnings     []string  `json:"warnings"`
	Skipped      int       `json:"skipped"`
	seen         map[string]bool
	projects     map[string]int
	titles       map[string]string
	include      func(id, group, revision string) bool
	retained     int
}

const MaxSourceFile = 64 << 20
const MaxSessions = 20000
const MaxRetained = 192 << 20

func Digest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func hash(v any) string         { b, _ := json.Marshal(v); return Digest(b) }
func ID(parts ...string) string { return hash(parts)[:32] }
func Short(text string, limit int) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\x00", ""))
	if len(text) <= limit {
		return text
	}
	n := 0
	for i := range text {
		if n >= limit {
			return text[:i]
		}
		n++
	}
	return text
}
func regular(root *os.Root, name string, limit int64) (*os.File, error) {
	if !filepath.IsLocal(name) {
		return nil, fs.ErrInvalid
	}
	for path := filepath.Dir(name); path != "."; path = filepath.Dir(path) {
		info, e := root.Lstat(path)
		if e != nil || !info.IsDir() {
			return nil, fs.ErrInvalid
		}
	}
	st, e := root.Lstat(name)
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, fs.ErrInvalid
	}
	f, e := root.Open(name)
	if e != nil {
		return nil, e
	}
	current, e := f.Stat()
	if e != nil || !current.Mode().IsRegular() || !os.SameFile(st, current) || current.Size() > limit {
		f.Close()
		return nil, fs.ErrInvalid
	}
	return f, nil
}
func read(root *os.Root, name string, limit int64) ([]byte, error) {
	f, e := regular(root, name, limit)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	var src io.Reader = f
	if strings.HasSuffix(name, ".zst") || strings.HasSuffix(name, ".zstd") {
		reader, e := zstd.NewReader(f, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(96<<20))
		if e != nil {
			return nil, e
		}
		defer reader.Close()
		src = reader
	}
	b, e := io.ReadAll(io.LimitReader(src, limit+1))
	if e != nil || int64(len(b)) > limit || !utf8.Valid(b) {
		return nil, fs.ErrInvalid
	}
	return bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), nil
}
func (i *Index) warn(name string) {
	i.Skipped++
	if len(i.Warnings) < 8 {
		i.Warnings = append(i.Warnings, Short(filepath.Base(name), 100)+" 无法读取、为空或超过限制")
	}
}
func (i *Index) add(t Thread, group, label, instructions string) error {
	if len(t.Messages) == 0 {
		return nil
	}
	if len(t.Messages) > 100000 {
		return errors.New("会话超过 100000 条消息，请缩小来源范围")
	}
	if len(i.Threads) >= MaxSessions {
		return errors.New("会话超过 20000 条，请选择更小的来源目录")
	}
	if i.seen[t.ID] {
		return nil
	}
	i.seen[t.ID] = true
	t.Group = ID(i.Source.Key, group)
	if group == "" {
		t.Group = ""
	} else if at, ok := i.projects[t.Group]; ok {
		i.Projects[at].Count++
	} else {
		i.projects[t.Group] = len(i.Projects)
		if label == "" {
			label = filepath.Base(strings.TrimRight(strings.ReplaceAll(group, "\\", "/"), "/"))
		}
		if label == "." || label == "" {
			label = i.Source.Name
		}
		i.Projects = append(i.Projects, Project{t.Group, Short(label, 100), 1, Short(instructions, 8192)})
	}
	t.Title = Short(strings.Join(strings.Fields(t.Title), " "), 130)
	if t.Title == "" {
		for _, m := range t.Messages {
			if m.Role == "user" {
				for _, part := range m.Parts {
					if part["type"] == "text" {
						t.Title = Short(strings.Join(strings.Fields(text(part, "text")), " "), 90)
						break
					}
				}
				if t.Title != "" {
					break
				}
			}
		}
	}
	if t.Title == "" {
		t.Title = i.Source.Name + " 对话"
	}
	t.Model = Short(t.Model, 512)
	for _, m := range t.Messages {
		if m.At > t.Updated {
			t.Updated = m.At
		}
	}
	t.Count = len(t.Messages)
	t.Revision = hash([]any{t, t.Messages})
	if i.include == nil || !i.include(t.ID, t.Group, t.Revision) {
		t.Messages = nil
	} else {
		for _, m := range t.Messages {
			payload, _ := json.Marshal(m)
			i.retained += len(payload)
		}
		if i.retained > MaxRetained {
			return errors.New("本批消息和附件超过 192 MiB，请分批选择项目")
		}
	}
	i.Threads = append(i.Threads, t)
	return nil
}

// Scan returns metadata only by default. Re-scanning a selection verifies
// the original revision before any workspace writes are committed.
func Scan(ctx context.Context, key, directory string, include func(id, group string) bool) (*Index, error) {
	var selection Selection
	if include != nil {
		selection.Include = func(id, group, _ string) bool { return include(id, group) }
	}
	return Review(ctx, key, directory, selection)
}

// Selection checks the exact open directory before reading its contents.
// Include controls which messages are retained, independently of the index.
type Selection struct {
	Check            func(*os.Root) error
	Include          func(id, group, revision string) bool
	SkipInstructions bool
}

func Review(ctx context.Context, key, directory string, selection Selection) (*Index, error) {
	source, err := Lookup(key)
	if err != nil {
		return nil, err
	}
	home, e := os.UserHomeDir()
	if e != nil {
		return nil, e
	}
	if key == "legacy" && strings.TrimSpace(directory) == "" {
		return nil, errors.New("请明确选择旧工作区的备份目录")
	}
	roots := source.Locations(home)
	if directory != "" {
		roots = []string{directory}
	}
	var root *os.Root
	for _, dir := range roots {
		dir = filepath.Clean(dir)
		if !filepath.IsAbs(dir) || filepath.Dir(dir) == dir {
			continue
		}
		if st, e := os.Lstat(dir); e == nil && st.IsDir() {
			candidate, err := os.OpenRoot(dir)
			if err == nil {
				cur, err := candidate.Stat(".")
				if err != nil || !os.SameFile(st, cur) {
					candidate.Close()
					continue
				}
				if directory == "" && len(roots) > 1 {
					matched := false
					for _, name := range source.baseDirs() {
						if _, err := candidate.Lstat(name); err == nil {
							matched = true
							break
						}
					}
					if !matched {
						candidate.Close()
						continue
					}
				}
				root = candidate
				break
			}
		}
	}
	if root == nil {
		return nil, errors.New("未找到此应用的数据目录。可以选择已复制到本机的备份根目录")
	}
	defer root.Close()
	if selection.Check != nil {
		if err := selection.Check(root); err != nil {
			return nil, err
		}
	}
	idx := &Index{
		Source:   source,
		Root:     root.Name(),
		Projects: []Project{},
		Threads:  []Thread{},
		Warnings: []string{},
		seen:     map[string]bool{},
		projects: map[string]int{},
		titles:   map[string]string{},
		include:  selection.Include,
	}
	if !selection.SkipInstructions && source.Instructions != "" {
		if data, e := read(root, source.Instructions, 32768); e == nil {
			idx.Instructions = strings.TrimSpace(string(data))
		}
	}
	if key == "codex" {
		idx.titleIndex(root)
	}
	for _, start := range source.baseDirs() {
		err = fs.WalkDir(root.FS(), filepath.ToSlash(start), func(name string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				idx.warn(name)
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			if d.IsDir() {
				if strings.Count(name, "/") > 12 || name != "." && key == "opencode" ||
					strings.HasPrefix(d.Name(), ".deleting-") {
					return fs.SkipDir
				}
				return nil
			}
			if !source.accepts(name) {
				return nil
			}
			file := filepath.FromSlash(name)
			if strings.HasSuffix(file, ".db") || strings.HasSuffix(file, ".sqlite") {
				if e := idx.sqlite(ctx, root, file); e != nil {
					if errors.Is(e, fs.ErrInvalid) {
						idx.warn(file)
						return nil
					}
					return e
				}
				return nil
			}
			data, e := read(root, file, MaxSourceFile)
			if e != nil {
				idx.warn(file)
				return nil
			}
			thread, group := idx.parse(ctx, root, file, data)
			if len(thread.Messages) == 0 {
				idx.warn(file)
				return nil
			}
			return idx.add(thread, group, "", "")
		})
		if err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(idx.Threads, func(a, b Thread) int {
		if a.Updated == b.Updated {
			return strings.Compare(a.ID, b.ID)
		}
		if a.Updated > b.Updated {
			return -1
		}
		return 1
	})
	idx.Revision = hash([]any{idx.Root, idx.Threads, idx.Projects, idx.Instructions})
	return idx, nil
}
