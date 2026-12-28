package native

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/shirou/gopsutil/v4/disk"
)

var invalidModelDrop = errors.New("请只拖入一个 GGUF 基础模型或其完整分片")

// Do not scan a dropped folder or load a model here. Read bounded metadata
// only, and identify all the parts to which the user's choice will apply.
func droppedGGUF(paths []string) (weight, string, error) {
	var empty weight
	if len(paths) == 0 || len(paths) > 1024 {
		return empty, "", invalidModelDrop
	}
	for _, path := range paths {
		if !filepath.IsAbs(path) || !gguf(path) || companion(path) != "" || !workspaceBaseName(filepath.Base(path)) ||
			len(path) > 4096 {
			return empty, "", invalidModelDrop
		}
	}
	v := diskWeight(paths[0], "custom", "", "")
	if v.partial || len(v.parts) == 0 {
		return empty, "", errors.New("模型不存在或分片不完整")
	}
	members := make(map[string]bool, len(v.parts))
	h := sha256.New()
	for _, path := range v.parts {
		f, e := os.OpenFile(path, os.O_RDONLY|workspaceReadFlag, 0)
		if e != nil {
			return empty, "", e
		}
		info, e := f.Stat()
		var header [8]byte
		if e == nil && info.Mode().IsRegular() {
			_, e = io.ReadFull(f, header[:])
		}
		f.Close()
		version := binary.LittleEndian.Uint32(header[4:])
		if e != nil || string(header[:4]) != "GGUF" || version < 2 || version > 3 {
			return empty, "", invalidModelDrop
		}
		fmt.Fprintf(h, "%s\x00%d\x00%d\n", filepath.Base(path), info.Size(), info.ModTime().UnixNano())
		members[filepath.Clean(path)] = true
	}
	for _, path := range paths {
		if !members[filepath.Clean(path)] {
			return empty, "", invalidModelDrop
		}
		delete(members, filepath.Clean(path))
	}
	if _, e := readBaseGGUF(v.path); e != nil {
		return empty, "", e
	}
	return v, fmt.Sprintf("%x", h.Sum(nil)), nil
}

func dropResult(v weight, stamp string, stored bool) M {
	return M{
		"path":     v.path,
		"name":     filepath.Base(v.path),
		"stamp":    stamp,
		"size":     v.size,
		"parts":    len(v.parts),
		"uploaded": stored,
		"quant":    v.q,
	}
}
func (s *Service) modelDrop(w http.ResponseWriter, r *http.Request, m M) (any, error) {
	client := location(r.Context())
	if !s.owner() || s.member != nil || client.Remote || r.Context().Value(limitedRemoteKey{}) == true ||
		r.Method != "POST" {
		return nil, noAccess
	}
	if paths := list(m["paths"]); len(paths) > 0 {
		if !client.Desktop || len(paths) > 1024 {
			return nil, noAccess
		}
		raw := make([]string, 0, len(paths))
		for _, entry := range paths {
			p, ok := entry.(string)
			if !ok {
				return nil, invalidModelDrop
			}
			raw = append(raw, p)
		}
		v, stamp, e := droppedGGUF(raw)
		if e != nil {
			return nil, e
		}
		if !s.owner() {
			return nil, noAccess
		}
		return dropResult(v, stamp, false), nil
	}
	if r.URL.Query().Get("upload") != "confirmed" {
		return nil, noAccess
	}
	limit := s.uploadBytes()
	if r.ContentLength > limit+(1<<20) {
		return nil, fmt.Errorf("文件超过当前上传上限 %d MiB", limit>>20)
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit+(1<<20))
	reader, e := r.MultipartReader()
	if e != nil {
		return nil, invalidModelDrop
	}
	root, e := s.openDataFolder(join(workspaceDir, "models"), true)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	if free, e := disk.Usage(root.Name()); e == nil && r.ContentLength > 0 && uint64(r.ContentLength) > free.Free {
		return nil, errors.New("模型目录可用空间不足")
	}
	id := "import-" + randomID()[:24]
	tmp := "." + id
	if e = root.Mkdir(tmp, 0700); e != nil {
		return nil, e
	}
	defer root.RemoveAll(tmp)
	dir, e := root.OpenRoot(tmp)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	paths := []string{}
	remaining := limit
	for {
		part, e := reader.NextPart()
		if e == io.EOF {
			break
		}
		if e != nil || len(paths) >= 1024 || part.FormName() != "files" {
			return nil, invalidModelDrop
		}
		name := part.FileName()
		if !workspaceBaseName(name) || strings.HasPrefix(name, ".") || !gguf(name) || companion(name) != "" {
			return nil, invalidModelDrop
		}
		f, e := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return nil, e
		}
		n, e := io.Copy(f, io.LimitReader(part, remaining+1))
		closed := f.Close()
		if n > remaining {
			return nil, fmt.Errorf("文件超过当前上传上限 %d MiB", limit>>20)
		}
		if e != nil {
			return nil, e
		}
		if closed != nil {
			return nil, closed
		}
		remaining -= n
		paths = append(paths, join(dir.Name(), name))
	}
	v, stamp, e := droppedGGUF(paths)
	if e != nil {
		return nil, e
	}
	if len(v.parts) != len(paths) {
		return nil, invalidModelDrop
	}
	dir.Close()
	if r.Context().Err() != nil || !s.owner() {
		return nil, noAccess
	}
	if e = root.Rename(tmp, id); e != nil {
		return nil, e
	}
	v.path = join(root.Name(), id, filepath.Base(v.path))
	s.invalidate()
	return dropResult(v, stamp, true), nil
}
