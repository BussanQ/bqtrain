package hostenv

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// retainTrainingLibrary runs only in a freshly installed, private environment.
// Limit the pinned wheel to its Python library and metadata. Use the wheel's
// own manifest so unrelated packages, including shared directories, survive.
func retainTrainingLibrary(dir, system string) error {
	site, launcher := "lib/python3.13/site-packages", "bin/unsloth"
	if system == "windows" {
		site, launcher = "Lib/site-packages", "Scripts/unsloth.exe"
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	site = filepath.FromSlash(site)
	info := "unsloth-" + strings.TrimPrefix(core, "unsloth==") + ".dist-info"
	record := filepath.Join(site, info, "RECORD")
	raw, err := root.ReadFile(record)
	if err != nil {
		return err
	}
	rows, err := csv.NewReader(bytes.NewReader(raw)).ReadAll()
	if err != nil {
		return err
	}
	var manifest bytes.Buffer
	w := csv.NewWriter(&manifest)
	parents := map[string]bool{}
	for _, row := range rows {
		if len(row) != 3 {
			return fs.ErrInvalid
		}
		name := filepath.FromSlash(row[0])
		file := filepath.Join(site, name)
		if file != filepath.FromSlash(launcher) {
			if !filepath.IsLocal(name) || filepath.Clean(name) != name {
				return fs.ErrInvalid
			}
			pkg, _, ok := strings.Cut(row[0], "/")
			if ok && (pkg == "unsloth" || pkg == info && row[0] != info+"/entry_points.txt") {
				if err = w.Write(row); err != nil {
					return err
				}
				continue
			}
			for parent := filepath.Dir(file); parent != site && parent != "."; parent = filepath.Dir(parent) {
				parents[parent] = true
			}
		}
		if err = root.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	w.Flush()
	if err = w.Error(); err != nil {
		return err
	}
	var dirs []string
	for parent := range parents {
		dirs = append(dirs, parent)
	}
	slices.Sort(dirs)
	for i := len(dirs) - 1; i >= 0; i-- {
		// Remove empty directories only. Other wheels may share this path.
		_ = root.Remove(dirs[i])
	}
	if _, err = root.Stat(filepath.Join(site, "unsloth", "__init__.py")); err != nil {
		return err
	}
	// Never write through a link into the package manager's cache.
	if err = root.Remove(record); err != nil {
		return err
	}
	return root.WriteFile(record, manifest.Bytes(), 0600)
}
