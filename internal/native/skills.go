package native

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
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
		Name          string
		Description   string
		License       string
		UserInvocable *bool             `yaml:"user-invocable"`
		DisableAuto   bool              `yaml:"disable-model-invocation"`
		Allowed       any               `yaml:"allowed-tools"`
		Metadata      map[string]string `yaml:"metadata"`
	}
	if !ok || !strings.HasPrefix(raw, "---\n") || yaml.Unmarshal([]byte(front), &header) != nil ||
		!skillName.MatchString(header.Name) ||
		name != "" && name != header.Name ||
		header.Description == "" ||
		len(raw) > 1<<20 {
		return nil, errors.New("无效的 SKILL.md 名称或说明")
	}
	return M{
		"name":            header.Name,
		"description":     header.Description,
		"license":         header.License,
		"user_invocable":  header.UserInvocable == nil || *header.UserInvocable,
		"agent_invocable": !header.DisableAuto, "allowed_tools": header.Allowed, "metadata": header.Metadata,
		"instructions": strings.TrimSpace(body),
		"markdown":     raw,
		"source":       "workspace",
		"valid":        true,
		"enabled":      true,
	}, nil
}
func skillMarkdown(name string, m M) []byte {
	front, _ := yaml.Marshal(map[string]string{"name": name, "description": str(m, "description")})
	return []byte("---\n" + string(front) + "---\n" + str(m, "instructions") + "\n")
}
func editSkill(doc, m M) ([]byte, error) {
	front, _, ok := strings.Cut(strings.TrimPrefix(str(doc, "markdown"), "---\n"), "\n---\n")
	var header yaml.Node
	if !ok || yaml.Unmarshal([]byte(front), &header) != nil || len(header.Content) != 1 ||
		header.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("请编辑技能源文件")
	}
	fields := header.Content[0]
	found := false
	for i := 0; i+1 < len(fields.Content); i += 2 {
		if fields.Content[i].Value == "description" {
			found = true
			if e := fields.Content[i+1].Encode(str(m, "description")); e != nil {
				return nil, e
			}
		}
	}
	if !found {
		return nil, errors.New("请编辑技能源文件中的说明")
	}
	head, e := yaml.Marshal(&header)
	if e != nil {
		return nil, e
	}
	return []byte("---\n" + string(head) + "---\n" + str(m, "instructions") + "\n"), nil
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
	if e != nil {
		v = M{"valid": false, "name": id, "markdown": string(b), "source": "workspace"}
	}
	v["path"] = join(dir.Name(), "SKILL.md")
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
	if p == "skills/config/locations" && (r.Method == "GET" || r.Method == "PUT") {
		return s.skillSources(r, m)
	}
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
	project := r.URL.Query().Get("project_id")
	switch {
	case r.Method == "GET" && id == "":
		return s.skillIndex(s.db, project, "")
	case r.Method == "POST" && id == "":
		id = str(m, "name")
		if e := saveSkill(root, id, skillMarkdown(id, m), false); e != nil {
			return nil, e
		}
		return readSkill(root, id)
	case r.Method == "PUT" && (action == "enabled" || id == ""):
		return s.skillSettings(s.db, project, id, m)
	}
	var item M
	if r.Method == "GET" && action == "source" && r.URL.Query().Get("workspace") == "true" {
		item, e = readSkill(root, id)
		if item == nil {
			return nil, e
		}
	} else if r.Method == "GET" {
		docs, err := s.skillIndex(s.db, project, id)
		if err != nil {
			return nil, err
		}
		if len(docs) == 0 {
			return nil, pass
		}
		item = docs[0]
		for _, doc := range docs {
			if doc["valid"] == true && doc["shadowed"] != true {
				item = doc
				break
			}
		}
	} else {
		item, e = readSkill(root, id)
		if e != nil && (item == nil || !(r.Method == "PUT" && action == "source" || r.Method == "DELETE" && r.URL.Query().Get("broken") == "true")) {
			return nil, e
		}
	}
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
		raw := []byte(str(m, "content"))
		if action == "" {
			raw, e = editSkill(item, m)
			if e != nil {
				return nil, e
			}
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
		if err != nil || u.Scheme != "https" || u.User != nil ||
			(u.Host != "github.com" && u.Host != "raw.githubusercontent.com") {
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

// Only the user's message can select a skill. A skill grants no new tools.
// Linked documents and external providers require the precise version
// reviewed in the composer. Never store the injected body in chat history.
func (s *Service) resolveTurnSkills(req M) (string, error) {
	messages := list(req["messages"])
	if len(messages) == 0 {
		return "", nil
	}
	user := obj(messages[len(messages)-1])
	if user["role"] != "user" {
		return "", nil
	}
	text := str(user, "content")
	if parts := list(user["content"]); len(parts) > 0 && obj(parts[0])["type"] == "text" {
		text = str(obj(parts[0]), "text")
	}
	selected, reviewed := req["skill_selection"].(M)
	if reviewed && len(selected) == 0 {
		return "", nil
	}
	names := skillMentions(text)
	if len(names) == 0 && len(selected) == 0 {
		return "", nil
	}
	project := ""
	if id := str(req, "thread_id"); id != "" {
		p, e := one(s.db, "SELECT project_id AS project FROM chat_threads WHERE id=?", id)
		if e != nil {
			return "", e
		}
		project = str(p, "project")
	}
	external := str(req, "provider_id") != "" || str(req, "external_model") != ""
	var out []string
	size := 0
	for _, name := range names {
		if reviewed && str(selected, name) == "" {
			continue
		}
		doc, e := s.activeSkill(s.db, project, name)
		if e != nil || doc["user_invocable"] == false {
			continue
		}
		if reviewed {
			if selected[name] != doc["digest"] {
				return "", projectConflict
			}
		} else if external || doc["linked"] == true {
			continue
		}
		body := str(doc, "instructions")
		size += len(body)
		if size > 64<<10 {
			return "", errors.New("所选技能超过 64 KiB")
		}
		out = append(out, body)
	}
	if reviewed && len(out) != len(selected) {
		return "", errors.New("所选技能或消息已变化，请重新检查")
	}
	return strings.Join(out, "\n\n"), nil
}
func (s *Service) skillInstructions(req M) string {
	text, _ := s.resolveTurnSkills(req)
	return text
}
