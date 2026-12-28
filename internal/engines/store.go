package engines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"time"

	"bqtrain/internal/hostenv"
)

// Store is owned by the Go service. The caller serializes mutations with
// startup and keeps the active installation leased until process exit.
type Store struct {
	Root     string
	Platform Platform
}
type Generation struct {
	Dir     string `json:"dir"`
	Version string `json:"version"`
	Profile string `json:"profile"`
	WSL     bool   `json:"wsl,omitempty"`
	Created int64  `json:"created"`
}
type Status struct {
	Release
	Current  *Generation `json:"current,omitempty"`
	Previous *Generation `json:"previous,omitempty"`
	Problem  string      `json:"problem,omitempty"`
	Ready    bool        `json:"ready"`
	Custom   bool        `json:"custom,omitempty"`
}
type registry struct {
	Current  *Generation `json:"current,omitempty"`
	Previous *Generation `json:"previous,omitempty"`
}

type Runtime struct {
	ID         string
	Executable string
	Script     string
	Directory  string
	WSL        bool
}

var generationRE = regexp.MustCompile(`^install-[0-9]{1,20}$`)

func (s Store) base(id string) string {
	return filepath.Join(s.Root, "engines", "managed", id)
}
func (s Store) Data(id string) string {
	return filepath.Join(s.Root, "engines", "data", id)
}
func (s Store) read(id string) (registry, error) {
	var versions registry
	if !Managed(id) {
		return versions, errPackage
	}
	raw, e := os.ReadFile(filepath.Join(s.base(id), "installed.json"))
	if os.IsNotExist(e) {
		return versions, nil
	}
	if e != nil {
		return versions, e
	}
	if len(raw) > 64<<10 || json.Unmarshal(raw, &versions) != nil {
		return registry{}, errPackage
	}
	for _, g := range []*Generation{versions.Current, versions.Previous} {
		if g != nil && (!generationRE.MatchString(g.Dir) || g.Version == "" || g.Profile == "") {
			return registry{}, errPackage
		}
	}
	if versions.Previous != nil && (versions.Current == nil || versions.Previous.Dir == versions.Current.Dir) {
		return registry{}, errPackage
	}
	return versions, nil
}
func (s Store) write(id string, v registry) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return hostenv.WritePrivate(filepath.Join(s.base(id), "installed.json"), b)
}
func executable(name string) bool {
	st, e := os.Stat(name)
	return e == nil && st.Mode().IsRegular() && (runtime.GOOS == "windows" || st.Mode()&0111 != 0)
}
func customPath(id string) string {
	switch id {
	case Audio:
		return os.Getenv("BQTRAIN_AUDIOCPP_BIN")
	case Whisper:
		return os.Getenv("BQTRAIN_WHISPER_BIN")
	case FastFlow:
		return os.Getenv("BQTRAIN_FLM_BIN")
	case Lemonade:
		return os.Getenv("BQTRAIN_LEMONADE_BIN")
	case VLLM:
		return os.Getenv("BQTRAIN_VLLM_PYTHON")
	case SGLang:
		return os.Getenv("BQTRAIN_SGLANG_PYTHON")
	}
	return ""
}
func (s Store) resolve(r Release, g *Generation) (Runtime, error) {
	rt := Runtime{ID: r.ID, WSL: r.WSL}
	if g == nil {
		return rt, fmt.Errorf("请先安装 %s", r.Name)
	}
	if g.Profile != r.Profile || g.WSL != r.WSL {
		return rt, errors.New("运行时与当前硬件不匹配，请重新安装")
	}
	dir := filepath.Join(s.base(r.ID), g.Dir)
	st, e := os.Lstat(dir)
	if e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return rt, errors.New("未找到引擎目录，请修复")
	}
	if r.WSL {
		if _, e = os.Stat(filepath.Join(dir, "ready")); e != nil {
			return rt, errPackage
		}
		rt.Directory = wslDirectory(s.Root, g.Dir)
		rt.Executable = rt.Directory + "/" + r.entry
		return rt, nil
	}
	rt.Directory = dir
	rt.Executable = filepath.Join(dir, filepath.FromSlash(r.entry))
	if !executable(rt.Executable) {
		return rt, fmt.Errorf("运行时不完整，请修复 %s", r.Name)
	}
	if r.script != "" {
		rt.Script = filepath.Join(dir, r.script)
		if st, e = os.Stat(rt.Script); e != nil || !st.Mode().IsRegular() {
			return rt, errPackage
		}
	}
	return rt, nil
}
func (s Store) Runtime(id string) (Runtime, error) {
	r := s.Platform.Release(id)
	if r.Reason != "" {
		return Runtime{}, errors.New(r.Reason)
	}
	if file := customPath(id); file != "" && !r.WSL {
		if !filepath.IsAbs(file) || !executable(file) {
			return Runtime{}, errors.New("请检查自定义引擎的绝对路径和执行权限")
		}
		return Runtime{ID: id, Executable: file, Directory: filepath.Dir(file)}, nil
	}
	v, e := s.read(id)
	if e != nil {
		return Runtime{}, e
	}
	return s.resolve(r, v.Current)
}
func (s Store) Status(id string) Status {
	r := s.Platform.Release(id)
	v, e := s.read(id)
	x := Status{Release: r, Current: v.Current, Previous: v.Previous, Custom: customPath(id) != "" && !r.WSL}
	if e != nil {
		x.Problem = e.Error()
		return x
	}
	if r.Reason == "" && (x.Custom || v.Current != nil) {
		_, e = s.Runtime(id)
		if e != nil {
			x.Problem = e.Error()
		} else {
			x.Ready = true
		}
	}
	return x
}
func (s Store) retire(id string, g *Generation) error {
	if g == nil {
		return nil
	}
	if !Managed(id) || !generationRE.MatchString(g.Dir) {
		return errPackage
	}
	if g.WSL {
		if e := removeWSL(s.Root, g.Dir); e != nil {
			return e
		}
	}
	root, e := os.OpenRoot(s.base(id))
	if e != nil {
		return e
	}
	defer root.Close()
	return root.RemoveAll(g.Dir)
}

func (s Store) Apply(ctx context.Context, id, action string, log Progress) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	r := s.Platform.Release(id)
	v, e := s.read(id)
	if e != nil {
		return e
	}
	if customPath(id) != "" && !r.WSL {
		return errors.New("宿主指定的运行时不能在应用内修改")
	}
	switch action {
	case "remove":
		if v.Current == nil {
			return nil
		}
		if e = s.write(id, registry{}); e != nil {
			return e
		}
		return errors.Join(s.retire(id, v.Current), s.retire(id, v.Previous))
	case "rollback":
		if _, e = s.resolve(r, v.Previous); e != nil {
			return e
		}
		return s.write(id, registry{Current: v.Previous, Previous: v.Current})
	case "install", "repair", "update":
		if r.Reason != "" {
			return errors.New(r.Reason)
		}
	default:
		return errors.New("未知运行时操作")
	}
	if log == nil {
		log = func(string, int64, int64, string) {}
	}
	return s.stage(ctx, r, v, log, s.provision)
}

type setup func(context.Context, Release, string, Progress) error

func (s Store) stage(ctx context.Context, r Release, v registry, log Progress, prepare setup) error {
	base := s.base(r.ID)
	if e := os.MkdirAll(base, 0700); e != nil {
		return e
	}
	dir, e := os.MkdirTemp(base, "install-")
	if e != nil {
		return e
	}
	g := &Generation{
		Dir:     filepath.Base(dir),
		Version: r.Version,
		Profile: r.Profile,
		Created: time.Now().UnixMilli(),
		WSL:     r.WSL,
	}
	ok := false
	defer func() {
		if !ok {
			_ = s.retire(r.ID, g)
		}
	}()
	log("prepare", 0, 0, fmt.Sprintf("准备 %s %s", r.Name, r.Version))
	if e = prepare(ctx, r, dir, log); e != nil {
		return e
	}
	if _, e = s.resolve(r, g); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	// A broken current installation must not displace a known good backup.
	spare := v.Current
	retired := v.Previous
	if spare != nil {
		if _, e = s.resolve(r, spare); e != nil {
			spare, retired = v.Previous, v.Current
		}
	}
	if e = s.write(r.ID, registry{Current: g, Previous: spare}); e != nil {
		return e
	}
	ok = true
	if e = s.retire(r.ID, retired); e != nil {
		log("cleanup", 0, 0, "旧版本未清理完成，当前版本已就绪")
	}
	return nil
}

// InstalledVersion reads only the managed registry. It does not start the
// engine, enter WSL, probe hardware or resolve user-supplied executables.
func (s Store) InstalledVersion(id string) string {
	if !Managed(id) || customPath(id) != "" {
		return ""
	}
	reg, e := s.read(id)
	if e != nil || reg.Current == nil {
		return ""
	}
	return reg.Current.Version
}
