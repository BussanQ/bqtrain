// Package desktopprofile owns only BQTrain's short-lived third-party
// inference entry. Existing entries and other profile files are not read.
package desktopprofile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

type Object = map[string]any

const (
	index  = "_meta.json"
	marker = ".bqtrain-link.json"
)

type registration struct {
	ID            string `json:"id"`
	Previous      any    `json:"previous"`
	HadPrevious   bool   `json:"had_previous"`
	HadIndex      bool   `json:"had_index"`
	HadEntries    bool   `json:"had_entries"`
	ProfileDigest string `json:"profile_digest"`
}
type State struct {
	Revision        string
	Linked, Pending bool
}

var ErrChange = errors.New("Claude Desktop 的活动配置已更改，请重新检测")
var ErrData = errors.New("Claude Desktop 配置不可读，未更改任何配置")

func hash(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func read(root *os.Root, name string) ([]byte, error) {
	info, e := root.Lstat(name)
	if errors.Is(e, fs.ErrNotExist) {
		return nil, nil
	}
	if e != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, ErrData
	}
	file, e := root.Open(name)
	if e != nil {
		return nil, ErrData
	}
	defer file.Close()
	st, e := file.Stat()
	if e != nil || !st.Mode().IsRegular() || !os.SameFile(st, info) {
		return nil, ErrData
	}
	b, e := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if e != nil || len(b) > 1<<20 || len(b) == 0 {
		return nil, ErrData
	}
	return b, nil
}
func open(path string, makeDir bool) (*os.Root, error) {
	if !filepath.IsAbs(path) {
		return nil, ErrData
	}
	if makeDir {
		if e := os.MkdirAll(path, 0700); e != nil {
			return nil, e
		}
	}
	st, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	if !st.IsDir() {
		return nil, ErrData
	}
	return os.OpenRoot(path)
}
func decode(b []byte) (Object, error) {
	data := Object{}
	if b != nil {
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		if d.Decode(&data) != nil || data == nil || !json.Valid(b) {
			return nil, ErrData
		}
		if v, ok := data["entries"]; ok {
			a, ok := v.([]any)
			if !ok {
				return nil, ErrData
			}
			for _, x := range a {
				if _, ok := x.(Object); !ok {
					return nil, ErrData
				}
			}
		}
		if v := data["appliedId"]; v != nil {
			if _, ok := v.(string); !ok {
				return nil, ErrData
			}
		}
	}
	return data, nil
}
func load(root *os.Root) (State, Object, registration, error) {
	var reg registration
	var state State
	b, e := read(root, index)
	if e != nil {
		return state, nil, reg, e
	}
	data, e := decode(b)
	if e != nil {
		return state, nil, reg, e
	}
	record, e := read(root, marker)
	if e != nil {
		return state, nil, reg, e
	}
	state.Revision = hash(append(append(b, 0), record...))
	reg.HadIndex = b != nil
	if record != nil {
		if json.Unmarshal(record, &reg) != nil {
			return state, nil, reg, ErrData
		}
		if parsed, err := uuid.Parse(reg.ID); err != nil || parsed.String() != reg.ID || len(reg.ProfileDigest) != 64 {
			return state, nil, reg, ErrData
		}
		state.Pending = true
		state.Linked = data["appliedId"] == reg.ID
	}
	return state, data, reg, nil
}
func Inspect(path string) (State, error) {
	root, e := open(path, false)
	if errors.Is(e, fs.ErrNotExist) {
		return State{Revision: hash([]byte{0})}, nil
	}
	if e != nil {
		return State{}, e
	}
	defer root.Close()
	state, _, _, e := load(root)
	return state, e
}
func write(root *os.Root, name string, bytes []byte, replace bool) error {
	tmp := name
	if replace {
		tmp = ".tmp-" + uuid.NewString()
	}
	f, e := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	_, e = f.Write(bytes)
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e == nil {
		e = closeErr
	}
	if e == nil && replace {
		e = root.Rename(tmp, name)
	}
	if e != nil {
		_ = root.Remove(tmp)
	}
	return e
}

func Link(path, revision, base, token, model string) error {
	if !strings.HasPrefix(base, "http://127.0.0.1:") || token == "" || model == "" {
		return ErrData
	}
	root, e := open(path, true)
	if e != nil {
		return e
	}
	defer root.Close()
	state, data, reg, e := load(root)
	if e != nil {
		return e
	}
	if revision != state.Revision || state.Pending {
		return ErrChange
	}
	reg.Previous, reg.HadPrevious = data["appliedId"]
	entries, hadEntries := data["entries"].([]any)
	reg.HadEntries = hadEntries
	reg.ID = uuid.NewString()
	cfg := Object{"deploymentDisplayName": "BQTrain", "inferenceProvider": "gateway", "inferenceGatewayBaseUrl": base,
		"inferenceGatewayApiKey": token, "inferenceGatewayAuthScheme": "bearer", "modelDiscoveryEnabled": false,
		"inferenceModels":   []Object{{"name": model, "labelOverride": "BQTrain · " + model}},
		"toolSearchEnabled": false, "inferenceStreamIdleTimeoutSec": 1200}
	profile, e := json.MarshalIndent(cfg, "", "  ")
	if e != nil {
		return e
	}
	reg.ProfileDigest = hash(profile)
	data["appliedId"] = reg.ID
	data["entries"] = append(entries, Object{"id": reg.ID, "name": "BQTrain"})
	meta, e := json.MarshalIndent(data, "", "  ")
	if e != nil || len(meta) > 1<<20 {
		return ErrData
	}
	record, _ := json.Marshal(reg)
	if e = write(root, marker, record, false); e != nil {
		return e
	}
	if e = write(root, reg.ID+".json", profile, false); e != nil {
		root.Remove(marker)
		return e
	}
	// Detect another editor's changes between preview and activation.
	previous, err := read(root, index)
	if err != nil || hash(append(previous, 0)) != revision {
		e = ErrChange
	} else {
		e = write(root, index, meta, true)
	}
	if e != nil {
		root.Remove(reg.ID + ".json")
		root.Remove(marker)
	}
	return e
}

// Preserve edits made while the profile was active. If the user selected
// another profile, leave that selection in place instead of rolling it back.
func Restore(path, revision string) error {
	root, e := open(path, false)
	if errors.Is(e, fs.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	defer root.Close()
	state, data, reg, e := load(root)
	if e != nil || !state.Pending {
		return e
	}
	if revision != "" && state.Revision != revision {
		return ErrChange
	}
	doc, e := read(root, reg.ID+".json")
	if e != nil {
		return e
	}
	if doc != nil && hash(doc) != reg.ProfileDigest {
		return errors.New("BQTrain 临时配置已被其他程序修改，请手动检查后恢复")
	}
	if state.Linked {
		if reg.HadPrevious {
			data["appliedId"] = reg.Previous
		} else {
			delete(data, "appliedId")
		}
	}
	entries, hadEntries := data["entries"].([]any)
	var keep = []any{}
	for _, raw := range entries {
		if raw.(Object)["id"] != reg.ID {
			keep = append(keep, raw)
		}
	}
	if hadEntries {
		if len(keep) > 0 || reg.HadEntries {
			data["entries"] = keep
		} else {
			delete(data, "entries")
		}
	}
	current, _, _, e := load(root)
	if e != nil || current.Revision != state.Revision {
		return ErrChange
	}
	if !reg.HadIndex && len(data) == 0 {
		if e = root.Remove(index); e != nil && !errors.Is(e, fs.ErrNotExist) {
			return e
		}
	} else if hadEntries || state.Linked {
		b, e := json.MarshalIndent(data, "", "  ")
		if e != nil {
			return e
		}
		if e = write(root, index, b, true); e != nil {
			return e
		}
	}
	if doc != nil {
		if e = root.Remove(reg.ID + ".json"); e != nil {
			return e
		}
	}
	return root.Remove(marker)
}
