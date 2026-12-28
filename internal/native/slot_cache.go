package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A slot can contain the entire conversation, even after a short request.
// One request outside a saved owner chat disqualifies the whole process.
// Borrowed model descriptors share this pointer with their host.
type savedConversation struct{}
type slotSession struct {
	key           string
	count         int
	revision      uint64
	used, private atomic.Bool
}
type slotStore struct {
	enabled  atomic.Bool
	revision atomic.Uint64
	mu       sync.Mutex
}

const slotDiskLimit = 10 << 30

var slotFile = regexp.MustCompile(`^([0-9a-f]{64}-[0-9]{1,2})-([0-9a-f]{64})\.kv$`)
var slotStaging = regexp.MustCompile(`^stage-[0-9a-f]{48}\.part$`)

func (s *Service) slotDir(create bool) (*os.Root, error) {
	return s.openDataFolder(filepath.Join(workspaceDir, "llama-slots"), create)
}

// Use the engine build, weight stamps and all effective loading arguments.
// The per-launch alias and loopback connection are deliberately excluded.
func (s *Service) slotArgs(srv *server, bin string, args []string) []string {
	if srv.privateHelper || !s.slots.enabled.Load() || s.member != nil || srv.engine != "llama.cpp" ||
		len(srv.adapters) > 0 ||
		slices.Contains(args, "--lora") ||
		slices.Contains(args, "--lora-scaled") ||
		slices.Contains(args, "--no-cache-prompt") {
		return args
	}
	identity := slices.Clone(args)
	count := 1
	for i, a := range identity {
		if i > 0 && args[i-1] == "--alias" {
			identity[i] = ""
		}
		if i > 0 && args[i-1] == "--parallel" {
			count, _ = strconv.Atoi(a)
		}
	}
	if count < 1 || count > 64 {
		return args
	}
	for _, p := range append([]string{bin, srv.file, srv.proj, srv.ple}, srv.dependencies...) {
		if p == "" {
			continue
		}
		stamp, e := modelFileStamp(p)
		if e != nil {
			return args
		}
		identity = append(identity, p, stamp)
	}
	dir, e := s.slotDir(true)
	if e != nil {
		return args
	}
	defer dir.Close()
	if info, err := dir.Stat("."); err != nil || info.Mode().Perm()&0077 != 0 && filepath.Separator != '\\' {
		return args
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(encode(identity))))
	srv.slots = &slotSession{key: key, count: count, revision: s.slots.revision.Load()}
	return append(args, "--slot-save-path", dir.Name())
}
func (session *slotSession) observe(ctx context.Context) {
	if session == nil {
		return
	}
	if ctx.Value(savedConversation{}) != true {
		session.private.Store(true)
		return
	}
	session.used.Store(true)
}

type slotEntry struct {
	name string
	size int64
	at   time.Time
}

func listSlotFiles(dir *os.Root) ([]slotEntry, error) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	items, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	var out []slotEntry
	for _, v := range items {
		name := v.Name()
		if !slotFile.MatchString(name) && !slotStaging.MatchString(name) {
			continue
		}
		info, e := dir.Lstat(name)
		if e != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, slotEntry{name, info.Size(), info.ModTime()})
	}
	slices.SortFunc(out, func(a, b slotEntry) int { return b.at.Compare(a.at) })
	return out, nil
}

func pruneSlotFiles(dir *os.Root, limit int64) (int64, error) {
	files, err := listSlotFiles(dir)
	if err != nil {
		return 0, err
	}
	var used int64
	seen := map[string]bool{}
	for _, v := range files {
		match := slotFile.FindStringSubmatch(v.name)
		if match == nil || v.size <= 0 || v.size > limit-used || seen[match[1]] {
			if err = dir.Remove(v.name); err != nil && !os.IsNotExist(err) {
				return used, err
			}
			continue
		}
		seen[match[1]] = true
		used += v.size
	}
	return used, nil
}

func (s *Service) cleanSlots(clear bool) (int64, error) {
	if s.member != nil {
		return 0, nil
	}
	if clear {
		s.slots.revision.Add(1)
	}
	s.slots.mu.Lock()
	defer s.slots.mu.Unlock()
	dir, err := s.slotDir(false)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer dir.Close()
	if clear || !s.slots.enabled.Load() {
		return pruneSlotFiles(dir, 0)
	}
	return pruneSlotFiles(dir, slotDiskLimit)
}

func verifySlotFile(ctx context.Context, dir *os.Root, name string) (string, error) {
	info, e := dir.Lstat(name)
	if e != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > slotDiskLimit {
		return "", os.ErrInvalid
	}
	f, e := dir.Open(name)
	if e != nil {
		return "", e
	}
	defer f.Close()
	before, e := f.Stat()
	if e != nil || !os.SameFile(before, info) {
		return "", os.ErrInvalid
	}
	sum := sha256.New()
	buf := make([]byte, 1<<20)
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, err := f.Read(buf)
		sum.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	if current, e := f.Stat(); e != nil || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return "", os.ErrInvalid
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// Retirement already owns the model exclusively and may hold a compute
// lease. Never queue a second lease behind it. Use only the private address.
func (srv *server) slotCall(ctx context.Context, id int, action, name string) error {
	req, e := http.NewRequestWithContext(
		ctx,
		"POST",
		srv.base+"/slots/"+strconv.Itoa(id)+"?action="+action,
		bytes.NewBufferString(encode(M{"filename": name})),
	)
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+srv.key)
	res, e := loopback.Do(req)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	var msg M
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&msg) != nil ||
		msg["error"] != nil ||
		num(msg, "id_slot") != id ||
		num(msg, "n_"+map[string]string{"save": "saved", "restore": "restored"}[action]) <= 0 {
		return errors.New("推理服务未确认缓存传输")
	}
	return nil
}
func (srv *server) saveSlot(ctx context.Context, dir *os.Root, id int) {
	name := "stage-" + randomID() + ".part"
	defer dir.Remove(name)
	if srv.slotCall(ctx, id, "save", name) != nil {
		return
	}
	digest, e := verifySlotFile(ctx, dir, name)
	if e != nil || dir.Chmod(name, 0600) != nil {
		return
	}
	_ = dir.Rename(name, srv.slots.key+"-"+strconv.Itoa(id)+"-"+digest+".kv")
}
func (srv *server) restoreSlot(ctx context.Context, dir *os.Root, v slotEntry) {
	// A restored snapshot is consumed once. Future evictions create fresh state.
	defer dir.Remove(v.name)
	match := slotFile.FindStringSubmatch(v.name)
	if match == nil {
		return
	}
	id, e := strconv.Atoi(strings.TrimPrefix(match[1], srv.slots.key+"-"))
	if e != nil || id < 0 || id >= srv.slots.count {
		return
	}
	digest, e := verifySlotFile(ctx, dir, v.name)
	if e != nil || digest != match[2] {
		return
	}
	if srv.slotCall(ctx, id, "restore", v.name) == nil {
		srv.slots.used.Store(true)
	}
}
func (s *Service) transferSlots(parent context.Context, srv *server, save bool) {
	session := srv.slots
	if session == nil || !s.slots.enabled.Load() || session.private.Load() || save && !session.used.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	s.slots.mu.Lock()
	defer s.slots.mu.Unlock()
	if ctx.Err() != nil || session.revision != s.slots.revision.Load() || !s.slots.enabled.Load() {
		return
	}
	dir, e := s.slotDir(false)
	if e != nil {
		return
	}
	defer dir.Close()
	if save {
		for i := 0; i < session.count && ctx.Err() == nil; i++ {
			srv.saveSlot(ctx, dir, i)
			if _, e = pruneSlotFiles(dir, slotDiskLimit); e != nil {
				break
			}
		}
		return
	}
	files, e := listSlotFiles(dir)
	if e != nil {
		return
	}
	for _, v := range files {
		if strings.HasPrefix(v.name, session.key+"-") {
			srv.restoreSlot(ctx, dir, v)
		}
	}
}

// Caller holds Service.mu, has checked all generation leases and will not
// admit further requests after marking the server as stopping.
func (s *Service) retireWithSlots(srv *server) {
	if srv.stopping {
		return
	}
	if srv.slots == nil || srv.slots.private.Load() || !srv.slots.used.Load() || !s.slots.enabled.Load() {
		srv.stop()
		return
	}
	srv.stopping = true
	s.wg.Go(func() {
		defer srv.cancel()
		s.transferSlots(s.ctx, srv, true)
	})
}
