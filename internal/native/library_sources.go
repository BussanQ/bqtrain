package native

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Library entries are an overlay. An id alone never authorizes a filesystem
// path: resolve it against the corresponding source before each operation.
func libraryRow(id, source, name string, st os.FileInfo) M {
	return M{"id": id, "name": name, "fileName": name, "source": source, "sizeBytes": st.Size(),
		"favorite": false, "contentType": workspaceType(name), "createdAt": st.ModTime().UnixMilli(),
		"updatedAt": st.ModTime().UnixMilli(), "fingerprint": workspaceFingerprint(st)}
}

func libraryRef(id string) (string, string) {
	typ, ref, _ := strings.Cut(id, ":")
	return typ, ref
}

func (s *Service) libraryUploads(want string) ([]M, error) {
	dir, e := s.libraryDir("uploads", false)
	if errors.Is(e, os.ErrNotExist) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	items, e := rows(s.db, `SELECT id,name,content_type contentType,created_at createdAt,updated_at updatedAt FROM library_uploads WHERE (?='' OR id=?)`, want, want)
	if e != nil {
		return nil, e
	}
	out := []M{}
	for _, item := range items {
		id := str(item, "id")
		if !uploadKey.MatchString(id) {
			continue
		}
		info, e := dir.Lstat(id)
		if e != nil || !info.Mode().IsRegular() {
			continue
		}
		v := libraryRow("upload:"+id, "uploaded", str(item, "name"), info)
		v["fileUrl"] = "/api/library/uploads/" + id + "/file"
		v["createdAt"], v["updatedAt"] = item["createdAt"], item["updatedAt"]
		if v["contentType"] == "application/octet-stream" && str(item, "contentType") != "" {
			v["contentType"] = item["contentType"]
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) libraryMedia(kind, want string) ([]M, error) {
	s.media.files.Lock()
	defer s.media.files.Unlock()
	dir, e := s.mediaRoot(kind, false)
	if errors.Is(e, os.ErrNotExist) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	flags, e := mediaFlags(dir)
	if e != nil {
		return nil, e
	}
	a := mediaAreas[kind]
	var ids []string
	if want != "" {
		ids = []string{want}
	} else {
		entries, e := fs.ReadDir(dir.FS(), ".")
		if e != nil {
			return nil, e
		}
		for _, entry := range entries {
			if id, ok := strings.CutSuffix(entry.Name(), a.ext); ok && mediaID.MatchString(id) && entry.Type().IsRegular() {
				ids = append(ids, id)
			}
		}
	}
	var out []M
	for _, id := range ids {
		info, e := readMediaRecord(dir, kind, id, flags)
		if e != nil || info["role"] == "source" {
			continue
		}
		st, e := dir.Lstat(id + a.ext)
		if e != nil || !st.Mode().IsRegular() {
			continue
		}
		v := libraryRow(kind+":"+id, kind, id+a.ext, st)
		v["contentType"] = a.mime
		v["archived"] = info["archived"]
		label := strings.Join(strings.Fields(str(info, "prompt")), " ")
		if name := str(info, "name"); name != "" {
			label = name
		}
		if label != "" {
			runes := []rune(label)
			v["name"] = string(runes[:min(len(runes), 60)])
		}
		out = append(out, v)
	}
	return out, nil
}

func splitLibraryRef(ref string) (string, string, error) {
	key, path, ok := strings.Cut(ref, ":")
	id, e := url.QueryUnescape(key)
	if !ok || key == "" || path == "" || e != nil {
		return "", "", os.ErrNotExist
	}
	return id, path, nil
}

func (s *Service) libraryAttachments(want string) ([]M, error) {
	var message, attachment string
	var e error
	if want != "" {
		message, attachment, e = splitLibraryRef(want)
		if e != nil {
			return nil, e
		}
	}
	// Keep payloads in SQLite during listings. Even a single message can
	// contain several tens of MiB of base64 audio or video.
	items, e := rows(s.db, `SELECT m.id messageId,t.id threadId,t.project_id projectId,t.title threadTitle,
	m.created_at createdAt,m.created_at updatedAt,json_extract(a.value,'$.name') name,
	json_extract(a.value,'$.id') attachmentId,json_extract(a.value,'$.contentType') contentType,
	coalesce(json_extract(a.value,'$.original.sizeBytes'),
	 length(CAST(json_extract(a.value,'$.content[0].text') AS blob)),
	 length(coalesce(json_extract(a.value,'$.content[0].image'),json_extract(a.value,'$.content[0].audio.data'),json_extract(a.value,'$.content[0].data')))*3/4) sizeBytes
	FROM chat_messages m JOIN chat_threads t ON t.id=m.thread_id
	JOIN json_each(CASE WHEN json_valid(m.attachments_json) THEN m.attachments_json ELSE '[]' END) a
	WHERE (?='' OR m.id=?) AND a.type='object' AND json_type(a.value,'$.id')='text'
	AND (?='' OR json_extract(a.value,'$.id')=?)`, message, message, attachment, attachment)
	if e != nil {
		return nil, e
	}
	for _, v := range items {
		v["id"] = "attachment:" + url.QueryEscape(str(v, "messageId")) + ":" + str(v, "attachmentId")
		if str(v, "name") == "" {
			v["name"] = "附件"
		}
		v["source"], v["fileName"], v["favorite"] = "attachment", v["name"], false
		if str(v, "contentType") == "" {
			v["contentType"] = workspaceType(str(v, "name"))
		}
	}
	return items, nil
}

var originalDigest = regexp.MustCompile("^[a-f0-9]{64}$")

func (s *Service) libraryAttachment(v M) (io.ReadSeeker, error) {
	var raw string
	e := s.db.QueryRow("SELECT attachments_json FROM chat_messages WHERE id=?", v["messageId"]).Scan(&raw)
	if e != nil {
		return nil, e
	}
	var attachments []M
	if json.Unmarshal([]byte(raw), &attachments) != nil {
		return nil, os.ErrNotExist
	}
	for _, a := range attachments {
		if a["id"] != v["attachmentId"] {
			continue
		}
		if digest := str(obj(a["original"]), "sha256"); originalDigest.MatchString(digest) {
			if root, e := s.openDataFolder(join(workspaceDir, "chat-originals"), false); e == nil {
				f, e := openWorkspaceFile(root, digest)
				root.Close()
				if e == nil {
					return f, nil
				}
			}
		}
		var text []string
		for _, part := range list(a["content"]) {
			p := obj(part)
			var data string
			switch str(p, "type") {
			case "image":
				data = str(p, "image")
				if !strings.HasPrefix(data, "data:") {
					continue
				}
			case "audio":
				data = str(obj(p["audio"]), "data")
				if data == "" {
					data = str(p, "audio")
				}
			case "file":
				data = str(p, "data")
			case "text":
				value := str(p, "text")
				if strings.HasPrefix(value, "<pasted_text ") && strings.HasSuffix(value, "\n</pasted_text>") {
					if _, body, ok := strings.Cut(value, ">\n"); ok {
						value = strings.TrimSuffix(body, "\n</pasted_text>")
					}
				}
				text = append(text, value)
			}
			if data != "" {
				if strings.HasPrefix(data, "data:") {
					header, body, ok := strings.Cut(data, ",")
					if !ok {
						return nil, os.ErrNotExist
					}
					if !strings.HasSuffix(header, ";base64") {
						plain, e := url.PathUnescape(body)
						return strings.NewReader(plain), e
					}
					data = body
				}
				b, e := base64.StdEncoding.DecodeString(data)
				if e != nil {
					return nil, errors.New("附件数据损坏")
				}
				return bytes.NewReader(b), nil
			}
		}
		if len(text) > 0 {
			return strings.NewReader(strings.Join(text, "\n")), nil
		}
	}
	return nil, os.ErrNotExist
}

func (s *Service) librarySandbox(session string) (*os.Root, error) {
	if id, ok := strings.CutPrefix(session, "project-"); ok {
		p, e := readProject(s.db, id)
		if e != nil {
			return nil, e
		}
		// Linking a project grants access in the project view only. Never
		// walk or delete files in user-selected directories from the Library.
		if str(p, "workingFolder") != "" {
			return nil, os.ErrPermission
		}
		return s.projectDir(p)
	}
	if !workspaceBaseName(session) || !scopeExists(s.db, "threads/"+session) {
		return nil, os.ErrNotExist
	}
	return s.openDataFolder(join(workspaceDir, "sandbox", session), false)
}

func modelFile(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".safetensors", ".gguf", ".pt", ".pth", ".bin":
		return true
	}
	return false
}

// Only managed relative paths are accepted here, even for older model ids
// which encode the absolute path as part of the id.
func (s *Service) libraryFileRoot(kind, ref string) (*os.Root, string, error) {
	switch kind {
	case "upload":
		if uploadKey.MatchString(ref) {
			dir, e := s.libraryDir("uploads", false)
			return dir, ref, e
		}
	case "sandbox":
		session, path, e := splitLibraryRef(ref)
		if e != nil {
			return nil, "", e
		}
		for _, part := range strings.Split(filepath.ToSlash(path), "/") {
			if !projectVisible(part, false) {
				return nil, "", os.ErrPermission
			}
		}
		dir, e := s.librarySandbox(session)
		return dir, path, e
	case "model":
		source, path, e := splitLibraryRef(ref)
		if e != nil {
			return nil, "", e
		}
		key := map[string]string{"training": "fineTunes", "exported": "exports"}[source]
		rel, e := filepath.Rel(s.workspaceLocation(key), path)
		if e != nil || key == "" || !filepath.IsLocal(rel) || !modelFile(rel) {
			return nil, "", os.ErrPermission
		}
		dir, e := s.libraryDir(key, false)
		return dir, rel, e
	case "dataset":
		if datasetFileName(ref) {
			dir, e := s.datasetDir("uploads", false)
			return dir, ref, e
		}
	}
	return nil, "", os.ErrNotExist
}

func (s *Service) libraryDiskFiles(ctx context.Context, kind, want string) ([]M, error) {
	if want != "" {
		dir, path, e := s.libraryFileRoot(kind, want)
		if e != nil {
			return nil, e
		}
		defer dir.Close()
		f, e := openWorkspaceFile(dir, path)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		info, e := f.Stat()
		if e != nil {
			return nil, e
		}
		name := filepath.Base(path)
		if kind == "dataset" {
			name = datasetUploadID.ReplaceAllString(name, "")
		}
		return []M{libraryRow(kind+":"+want, kind, name, info)}, nil
	}
	items := []M{}
	scan := func(root *os.Root, prefix, source, project, thread string) error {
		defer root.Close()
		return fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, e error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if path == "." {
				return e
			}
			if e != nil {
				return nil
			}
			if !projectVisible(d.Name(), false) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			name := d.Name()
			if kind == "model" {
				if !modelFile(name) {
					return nil
				}
				path = join(root.Name(), path)
			} else if kind == "dataset" {
				if !datasetFileName(path) {
					return nil
				}
				name = datasetUploadID.ReplaceAllString(name, "")
			}
			info, e := d.Info()
			if e != nil || !info.Mode().IsRegular() {
				return nil
			}
			v := libraryRow(prefix+path, source, name, info)
			if project != "" {
				v["projectId"] = project
			}
			if thread != "" {
				v["threadId"] = thread
			}
			items = append(items, v)
			return nil
		})
	}
	switch kind {
	case "sandbox":
		projects, e := rows(s.db, projectColumns+" WHERE coalesce(p.working_folder,'')='' AND p.root_path IS NOT NULL")
		if e != nil {
			return nil, e
		}
		for _, p := range projects {
			if dir, e := s.projectDir(p); e == nil {
				id := str(p, "id")
				if e = scan(dir, "sandbox:"+url.QueryEscape("project-"+id)+":", kind, id, ""); e != nil {
					return nil, e
				}
			}
		}
		if dir, e := s.openDataFolder(join(workspaceDir, "sandbox"), false); e == nil {
			defer dir.Close()
			entries, _ := fs.ReadDir(dir.FS(), ".")
			for _, d := range entries {
				id := d.Name()
				if !d.IsDir() || strings.HasPrefix(id, "project-") || !scopeExists(s.db, "threads/"+id) {
					continue
				}
				if sub, e := openWorkspaceDir(dir, id); e == nil {
					if e = scan(sub, "sandbox:"+url.QueryEscape(id)+":", kind, "", id); e != nil {
						return nil, e
					}
				}
			}
		}
	case "model":
		for source, key := range map[string]string{"training": "fineTunes", "exported": "exports"} {
			if dir, e := s.libraryDir(key, false); e == nil {
				if e = scan(dir, "model:"+source+":", source, "", ""); e != nil {
					return nil, e
				}
			}
		}
	case "dataset":
		if dir, e := s.datasetDir("uploads", false); e == nil {
			if e = scan(dir, "dataset:", kind, "", ""); e != nil {
				return nil, e
			}
		}
	}
	return items, nil
}

func (s *Service) librarySource(ctx context.Context, kind, ref string) ([]M, error) {
	switch kind {
	case "upload":
		return s.libraryUploads(ref)
	case "attachment":
		return s.libraryAttachments(ref)
	case "image", "video", "audio":
		return s.libraryMedia(kind, ref)
	case "sandbox", "model", "dataset":
		return s.libraryDiskFiles(ctx, kind, ref)
	}
	return nil, os.ErrNotExist
}

func (s *Service) libraryItem(ctx context.Context, id string) (M, error) {
	kind, ref := libraryRef(id)
	if ref == "" || len(id) > 8192 {
		return nil, os.ErrNotExist
	}
	items, e := s.librarySource(ctx, kind, ref)
	if e != nil {
		return nil, e
	}
	if len(items) != 1 || str(items[0], "id") != id {
		return nil, os.ErrNotExist
	}
	return items[0], nil
}

func (s *Service) libraryList(ctx context.Context, onlyFavorites bool) (M, error) {
	overlays, e := rows(s.db, `SELECT item_id id,name,favorite,folder_id folderId,opened_at openedAt,updated_at updatedAt,fingerprint FROM library_entries`)
	if e != nil {
		return nil, e
	}
	byID := map[string]M{}
	for _, entry := range overlays {
		byID[str(entry, "id")] = entry
	}
	items := []M{}
	ids := []string{}
	failed := []string{}
	for _, kind := range []string{"upload", "attachment", "image", "video", "audio", "sandbox", "model", "dataset"} {
		if ctx.Err() != nil || !s.owner() {
			return nil, noAccess
		}
		group, e := s.librarySource(ctx, kind, "")
		if e != nil {
			if kind == "upload" && errors.Is(e, os.ErrNotExist) {
				continue
			}
			failed = append(failed, kind)
			continue
		}
		for _, v := range group {
			id := str(v, "id")
			if meta := byID[id]; meta != nil {
				if stable := str(meta, "fingerprint"); stable == "" || kind == "upload" || stable == str(v, "fingerprint") {
					v["folderId"], v["openedAt"], v["favorite"] = meta["folderId"], meta["openedAt"], num(meta, "favorite") == 1
					if str(meta, "name") != "" {
						v["name"] = meta["name"]
					}
					if num(meta, "updatedAt") > num(v, "updatedAt") {
						v["updatedAt"] = meta["updatedAt"]
					}
				}
			}
			if v["favorite"] == true {
				ids = append(ids, id)
			}
			items = append(items, v)
		}
	}
	if onlyFavorites {
		return M{"ids": ids}, nil
	}
	sort.SliceStable(items, func(i, j int) bool { return num(items[i], "updatedAt") > num(items[j], "updatedAt") })
	folders, e := rows(s.db, libraryFolders+" ORDER BY updated_at DESC")
	if e != nil {
		return nil, e
	}
	diskInfo := libraryDisk(s.workspaceLocation("uploads"))
	if len(diskInfo) == 0 {
		diskInfo = libraryDisk(s.root)
	}
	return M{"items": items, "folders": folders, "disk": diskInfo, "unavailable": failed}, nil
}

func (s *Service) openLibraryItem(v M) (io.ReadSeeker, error) {
	kind, ref := libraryRef(str(v, "id"))
	switch kind {
	case "attachment":
		return s.libraryAttachment(v)
	case "image", "video", "audio":
		f, _, e := s.openMedia(kind, ref)
		return f, e
	default:
		dir, path, e := s.libraryFileRoot(kind, ref)
		if e != nil {
			return nil, e
		}
		defer dir.Close()
		return openWorkspaceFile(dir, path)
	}
}

const libraryFolders = "SELECT id,name,parent_id parentId,created_at createdAt,updated_at updatedAt FROM library_folders"
