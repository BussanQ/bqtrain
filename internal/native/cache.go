package native

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Keep all writes in real subdirectories of the selected cache. Existing HF
// snapshot leaf symlinks are read through os.Root, never used as write targets.
func cacheDir(root *os.Root, rel string) error {
	if !filepath.IsLocal(rel) {
		return errors.New("缓存路径无效")
	}
	dir := "."
	for _, component := range strings.Split(rel, string(filepath.Separator)) {
		dir = join(dir, component)
		info, err := root.Lstat(dir)
		if os.IsNotExist(err) {
			if err = root.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
				return err
			}
			info, err = root.Lstat(dir)
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("缓存子目录不能是链接或文件")
		}
	}
	return nil
}

// Copy a legacy Hugging Face partial into a private file. Leave the original
// available to the Hub client, and require a full digest before publication.
func seedPartial(ctx context.Context, root *os.Root, folder string, meta file, dst *os.File) error {
	if !hashRE.MatchString(meta.LFS.SHA256) {
		return nil
	}
	path := join(folder, "blobs", meta.LFS.SHA256+".incomplete")
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > meta.Size {
		return nil
	}
	f, err := root.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	remaining := info.Size()
	for remaining > 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, err := io.CopyN(dst, f, min(remaining, 1<<20))
		if err != nil {
			return err
		}
		remaining -= n
	}
	return nil
}

// Ollama blobs can be referenced by several manifests. They remain read-only,
// including when the user also scans the same directory as a custom folder.
func ollamaWeights(home string, seen map[string]bool) []weight {
	dir := os.Getenv("OLLAMA_MODELS")
	if !filepath.IsAbs(dir) {
		dir = join(home, ".ollama", "models")
	}
	base := join(dir, "manifests")
	var result []weight
	filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return nil
		}
		f, e := os.Open(path)
		if e != nil {
			return nil
		}
		defer f.Close()
		var manifest struct {
			Layers []struct{ MediaType, Digest string }
		}
		if json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&manifest) != nil {
			return nil
		}
		rel, e := filepath.Rel(base, path)
		if e != nil {
			return nil
		}
		name := strings.TrimPrefix(filepath.ToSlash(rel), "registry.ollama.ai/")
		for _, layer := range manifest.Layers {
			digest, ok := strings.CutPrefix(layer.Digest, "sha256:")
			if !ok || layer.MediaType != "application/vnd.ollama.image.model" || !hashRE.MatchString(digest) {
				continue
			}
			path := join(dir, "blobs", "sha256-"+digest)
			if seen[path] {
				continue
			}
			info, e := os.Lstat(path)
			if e != nil || !info.Mode().IsRegular() {
				continue
			}
			blob, e := os.Open(path)
			if e != nil {
				continue
			}
			var magic [4]byte
			_, e = io.ReadFull(blob, magic[:])
			blob.Close()
			if e != nil || string(magic[:]) != "GGUF" {
				continue
			}
			w := diskWeight(path, "ollama", "", "")
			w.label = name
			w.q = ""
			result = append(result, w)
			seen[path] = true
		}
		return nil
	})
	return result
}
