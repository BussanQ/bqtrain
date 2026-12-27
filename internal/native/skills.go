package native

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Skills are instruction documents. Import never installs or runs scripts.
var skillName = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,63}$")

func parseSkill(name string, b []byte) (M, error) {
	raw := strings.ReplaceAll(string(b), "\r\n", "\n")
	front, body, ok := strings.Cut(strings.TrimPrefix(raw, "---\n"), "\n---\n")
	var header struct {
		Name        string
		Description string
		License     string
	}
	if !ok || !strings.HasPrefix(raw, "---\n") || yaml.Unmarshal([]byte(front), &header) != nil ||
		!skillName.MatchString(header.Name) ||
		name != "" && name != header.Name ||
		header.Description == "" ||
		len(raw) > 1<<20 {
		return nil, errors.New("无效的 SKILL.md 名称或说明")
	}
	return M{
		"name":         header.Name,
		"description":  header.Description,
		"license":      header.License,
		"instructions": strings.TrimSpace(body),
		"markdown":     raw,
		"source":       "agents",
		"valid":        true,
		"enabled":      true,
	}, nil
}
func skillMarkdown(name string, m M) []byte {
	front, _ := yaml.Marshal(map[string]string{"name": name, "description": str(m, "description")})
	return []byte("---\n" + string(front) + "---\n" + str(m, "instructions") + "\n")
}
func readSkill(root *os.Root, id string) (M, error) {
	if !skillName.MatchString(id) {
		return nil, pass
	}
	dir, e := openWorkspaceDir(root, id)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	f, e := openWorkspaceFile(dir, "SKILL.md")
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := mediaRead(f, 1<<20)
	if e != nil {
		return nil, e
	}
	v, e := parseSkill(id, b)
	if e == nil {
		v["path"] = join(dir.Name(), "SKILL.md")
	}
	return v, e
}
func saveSkill(root *os.Root, id string, data []byte, replace bool) error {
	if _, e := parseSkill(id, data); e != nil {
		return e
	}
	if e := root.Mkdir(id, 0700); e != nil && (!replace || !os.IsExist(e)) {
		return e
	}
	dir, e := openWorkspaceDir(root, id)
	if e != nil {
		return e
	}
	defer dir.Close()
	temp := "." + randomID()
	if e = dir.WriteFile(temp, data, 0600); e != nil {
		return e
	}
	defer dir.Remove(temp)
	return dir.Rename(temp, "SKILL.md")
}
func (s *Service) skills(w http.ResponseWriter, r *http.Request, p string, m M) (any, error) {
	root, e := s.openDataFolder("skills", true)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	id, action, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(p, "skills"), "/"), "/")
	if r.Method == "POST" && id == "import" {
		return importSkills(w, r, root, action, m)
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	enabled := obj(s.get("bq_skills", M{}))
	switch {
	case r.Method == "GET" && id == "":
		entries, e := fs.ReadDir(root.FS(), ".")
		if e != nil {
			return nil, e
		}
		items := []M{}
		for _, d := range entries {
			if !d.IsDir() || !skillName.MatchString(d.Name()) {
				continue
			}
			item, e := readSkill(root, d.Name())
			if e != nil {
				continue
			}
			item["enabled"] = enabled[d.Name()] != false
			delete(item, "markdown")
			delete(item, "instructions")
			items = append(items, item)
		}
		return items, nil
	case r.Method == "POST" && id == "":
		id = str(m, "name")
		if e := saveSkill(root, id, skillMarkdown(id, m), false); e != nil {
			return nil, e
		}
		return readSkill(root, id)
	case r.Method == "PUT" && (action == "enabled" || id == ""):
		if id == "" {
			entries, e := fs.ReadDir(root.FS(), ".")
			if e != nil {
				return nil, e
			}
			for _, d := range entries {
				if d.IsDir() {
					enabled[d.Name()] = m["enabled"] == true
				}
			}
		} else {
			enabled[id] = m["enabled"] == true
		}
		return enabled, s.set("bq_skills", enabled)
	}
	item, e := readSkill(root, id)
	if e != nil {
		return nil, e
	}
	item["enabled"] = enabled[id] != false
	switch r.Method + " " + action {
	case "GET ":
		return item, nil
	case "GET source":
		return M{"content": item["markdown"]}, nil
	case "GET export":
		w.Header().Set("Content-Type", "application/zip")
		archive := zip.NewWriter(w)
		file, e := archive.Create(id + "/SKILL.md")
		if e == nil {
			_, e = io.WriteString(file, str(item, "markdown"))
		}
		if err := archive.Close(); e == nil {
			e = err
		}
		if e != nil {
			s.log("技能导出中断")
		}
		return nil, sent
	case "PUT source", "PUT ":
		raw := skillMarkdown(id, m)
		if action == "source" {
			raw = []byte(str(m, "content"))
		}
		if e = saveSkill(root, id, raw, true); e != nil {
			return nil, e
		}
		return readSkill(root, id)
	case "POST reveal":
		opener := "xdg-open"
		if runtime.GOOS == "darwin" {
			opener = "/usr/bin/open"
		} else if runtime.GOOS == "windows" {
			opener = "explorer"
		}
		return M{"success": true}, exec.CommandContext(r.Context(), opener, join(root.Name(), id)).Run()
	case "DELETE ":
		if e = root.Remove(join(id, "SKILL.md")); e != nil {
			return nil, e
		}
		_ = root.Remove(id)
		return M{"deleted": true}, nil
	}
	return nil, pass
}
func importSkills(w http.ResponseWriter, r *http.Request, root *os.Root, action string, m M) (M, error) {
	var data []byte
	var e error
	if action == "link" {
		u, err := url.Parse(str(m, "url"))
		if err != nil || u.Scheme != "https" || u.User != nil || (u.Host != "github.com" && u.Host != "raw.githubusercontent.com") {
			return nil, errors.New("请输入 GitHub 上的 SKILL.md 链接")
		}
		u.Host = "raw.githubusercontent.com"
		u.Path = strings.Replace(u.Path, "/blob/", "/", 1)
		req, _ := http.NewRequestWithContext(r.Context(), "GET", u.String(), nil)
		client := http.Client{
			Timeout:       25 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		res, err := client.Do(req)
		if err != nil {
			return nil, errors.New("无法下载技能")
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return nil, errors.New("请指定可读取的 GitHub SKILL.md 文件链接")
		}
		data, e = mediaRead(res.Body, 1<<20)
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, 17<<20)
		file, _, err := r.FormFile("file")
		if err != nil {
			return nil, err
		}
		defer file.Close()
		data, e = mediaRead(file, 16<<20)
		m["replace"] = r.FormValue("replace") == "true"
		m["preview"] = r.FormValue("preview") == "true"
		var selected []any
		for _, k := range r.MultipartForm.Value["names"] {
			selected = append(selected, k)
		}
		m["names"] = selected
	}
	if e != nil {
		return nil, e
	}
	contents := [][]byte{data}
	if bytes.HasPrefix(data, []byte("PK")) {
		archive, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if e != nil {
			return nil, e
		}
		contents = nil
		var total uint64
		for _, file := range archive.File {
			if filepath.Base(file.Name) != "SKILL.md" || !file.Mode().IsRegular() {
				continue
			}
			if file.UncompressedSize64 > 1<<20 || total+file.UncompressedSize64 > 16<<20 || len(contents) >= 256 {
				return nil, errors.New("技能包过大")
			}
			total += file.UncompressedSize64
			f, e := file.Open()
			if e != nil {
				return nil, e
			}
			raw, e := mediaRead(f, 1<<20)
			f.Close()
			if e != nil {
				return nil, e
			}
			contents = append(contents, raw)
		}
	}
	found, failures, imported := []M{}, []M{}, []string{}
	for _, raw := range contents {
		item, err := parseSkill("", raw)
		name := str(item, "name")
		if err == nil {
			_, stat := root.Lstat(name)
			found = append(
				found,
				M{"name": name, "description": item["description"], "files": 1, "scripts": 0, "exists": stat == nil},
			)
			if m["preview"] != true && slices.Contains(list(m["names"]), any(name)) {
				err = saveSkill(root, name, raw, m["replace"] == true)
				if err == nil {
					imported = append(imported, name)
				}
			}
		}
		if err != nil {
			failures = append(failures, M{"name": name, "error": err.Error()})
		}
	}
	return M{"found": found, "imported": imported, "failed": failures}, nil
}

// A saved instruction is included only when the user types its exact slash
// command. A model response or imported skill cannot grant any tool rights.
func (s *Service) skillInstructions(request M) string {
	messages := list(request["messages"])
	if len(messages) == 0 {
		return ""
	}
	user := obj(messages[len(messages)-1])
	if user["role"] != "user" {
		return ""
	}
	text := str(user, "content")
	if parts := list(user["content"]); len(parts) > 0 {
		text = str(obj(parts[0]), "text")
	}
	fields := strings.Fields(text)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return ""
	}
	name := strings.TrimPrefix(fields[0], "/")
	if !skillName.MatchString(name) || obj(s.get("bq_skills", nil))[name] == false {
		return ""
	}
	root, e := s.openDataFolder("skills", false)
	if e != nil {
		return ""
	}
	defer root.Close()
	doc, e := readSkill(root, name)
	if e != nil {
		return ""
	}
	return str(doc, "instructions")
}
