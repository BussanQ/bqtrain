package native

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var uploadKey = regexp.MustCompile("^[0-9a-f]{32}$")

func libraryName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 255 || strings.ContainsAny(name, "\x00\n\r") {
		return "", errors.New("请输入 1 至 255 字的名称")
	}
	return name, nil
}

func libraryParent(tx *sql.Tx, id string, value any) error {
	if value == nil {
		return nil
	}
	parent, ok := value.(string)
	if !ok || parent == "" {
		return errors.New("无效的资源文件夹")
	}
	var found, cycle bool
	e := tx.QueryRow(`WITH RECURSIVE chain(id,parent_id) AS (
 SELECT id,parent_id FROM library_folders WHERE id=?
 UNION SELECT f.id,f.parent_id FROM library_folders f JOIN chain c ON c.parent_id=f.id)
 SELECT EXISTS(SELECT 1 FROM chain),EXISTS(SELECT 1 FROM chain WHERE id=?)`, parent, id).Scan(&found, &cycle)
	if e != nil {
		return e
	}
	if !found {
		return os.ErrNotExist
	}
	if cycle {
		return errors.New("不能将文件夹移入自身或其子文件夹")
	}
	return nil
}

func (s *Service) libraryFolder(method, id string, m M) (M, error) {
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	f := M{"createdAt": now()}
	if id != "" {
		stored, e := rows(tx, libraryFolders+" WHERE id=?", id)
		if e != nil {
			return nil, e
		}
		if len(stored) == 0 {
			return nil, os.ErrNotExist
		}
		f = stored[0]
		if method == "DELETE" {
			// Moving children up one level preserves both files and metadata.
			if _, e = tx.Exec("UPDATE library_folders SET parent_id=?,updated_at=? WHERE parent_id=?", f["parentId"], now(), id); e != nil {
				return nil, e
			}
			if _, e = tx.Exec("UPDATE library_entries SET folder_id=?,updated_at=? WHERE folder_id=?", f["parentId"], now(), id); e != nil {
				return nil, e
			}
			if _, e = tx.Exec("DELETE FROM library_folders WHERE id=?", id); e != nil {
				return nil, e
			}
			return M{"ok": true}, tx.Commit()
		}
	} else {
		id = randomID()[:32]
	}
	if _, ok := m["parentId"]; ok {
		f["parentId"] = m["parentId"]
	}
	if _, ok := m["name"]; ok {
		f["name"] = m["name"]
	}
	if e = libraryParent(tx, id, f["parentId"]); e != nil {
		return nil, e
	}
	name, e := libraryName(str(f, "name"))
	if e != nil {
		return nil, e
	}
	f["name"], f["updatedAt"], f["id"] = name, now(), id
	_, e = tx.Exec(`INSERT INTO library_folders(id,name,parent_id,created_at,updated_at) VALUES(?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET name=excluded.name,parent_id=excluded.parent_id,updated_at=excluded.updated_at`,
		id, name, f["parentId"], f["createdAt"], f["updatedAt"])
	if e != nil {
		return nil, e
	}
	return f, tx.Commit()
}

func (s *Service) patchLibraryItem(v, m M, opened bool) (M, error) {
	id := str(v, "id")
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	items, e := rows(tx, "SELECT name,favorite,folder_id folderId,updated_at updatedAt,opened_at openedAt,fingerprint FROM library_entries WHERE item_id=?", id)
	if e != nil {
		return nil, e
	}
	overlay := M{"favorite": 0, "updatedAt": v["updatedAt"]}
	if len(items) > 0 && (str(items[0], "fingerprint") == "" || items[0]["fingerprint"] == v["fingerprint"] || v["source"] == "uploaded") {
		overlay = items[0]
	}
	if opened {
		overlay["openedAt"] = now()
	} else {
		if _, ok := m["name"]; ok {
			name, e := libraryName(str(m, "name"))
			if e != nil {
				return nil, e
			}
			overlay["name"] = name
		}
		if fav, ok := m["favorite"]; ok {
			if _, ok := fav.(bool); !ok {
				return nil, errors.New("无效的收藏状态")
			}
			overlay["favorite"] = fav
		}
		if folder, ok := m["folderId"]; ok {
			if e = libraryParent(tx, "", folder); e != nil {
				return nil, e
			}
			overlay["folderId"] = folder
		}
		overlay["updatedAt"] = now()
	}
	var fingerprint any
	if v["source"] == "sandbox" || v["source"] == "dataset" || strings.HasPrefix(id, "model:") {
		fingerprint = v["fingerprint"]
	}
	_, e = tx.Exec(`INSERT OR REPLACE INTO library_entries(item_id,name,favorite,folder_id,updated_at,opened_at,fingerprint) VALUES(?,?,?,?,?,?,?)`,
		id, overlay["name"], overlay["favorite"], overlay["folderId"], overlay["updatedAt"], overlay["openedAt"], fingerprint)
	if e != nil {
		return nil, e
	}
	return M{"ok": true}, tx.Commit()
}

func (s *Service) libraryUpload(w http.ResponseWriter, r *http.Request) (M, error) {
	dir, e := s.libraryDir("uploads", true)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	r.Body = http.MaxBytesReader(w, r.Body, 2<<30)
	mr, e := r.MultipartReader()
	if e != nil {
		return nil, errors.New("请选择要上传的文件")
	}
	saved := []M{}
	committed := false
	defer func() {
		if !committed {
			for _, f := range saved {
				dir.Remove(str(f, "id"))
			}
		}
	}()
	var folder any
	for {
		part, e := mr.NextPart()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
		switch part.FormName() {
		case "folderId":
			b, e := io.ReadAll(io.LimitReader(part, 65))
			if e != nil || len(b) > 64 {
				return nil, errors.New("无效的目标文件夹")
			}
			if len(b) > 0 {
				folder = string(b)
			}
		case "files", "file":
			if len(saved) >= 256 {
				return nil, errors.New("每次最多上传 256 个文件")
			}
			name := filepath.Base(strings.ReplaceAll(part.FileName(), "\\", "/"))
			if !workspaceBaseName(name) {
				return nil, errors.New("无效的文件名")
			}
			id := randomID()[:32]
			n, e := writeWorkspaceFile(dir, id, part, 512<<20, "")
			if e != nil {
				return nil, e
			}
			saved = append(saved, M{"id": id, "name": name, "contentType": workspaceType(name), "sizeBytes": n})
		default:
			return nil, errors.New("不支持的文件字段")
		}
	}
	if len(saved) == 0 {
		return nil, errors.New("未收到文件")
	}
	if !s.owner() {
		return nil, noAccess
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if e = libraryParent(tx, "", folder); e != nil {
		return nil, e
	}
	stamp := now()
	ids := []string{}
	for _, f := range saved {
		_, e = tx.Exec("INSERT INTO library_uploads(id,name,content_type,size_bytes,created_at,updated_at) VALUES(?,?,?,?,?,?)", f["id"], f["name"], f["contentType"], f["sizeBytes"], stamp, stamp)
		if e != nil {
			return nil, e
		}
		id := "upload:" + str(f, "id")
		if folder != nil {
			if _, e = tx.Exec("INSERT INTO library_entries(item_id,folder_id,updated_at) VALUES(?,?,?)", id, folder, stamp); e != nil {
				return nil, e
			}
		}
		ids = append(ids, id)
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	committed = true
	return M{"ids": ids}, nil
}

func libraryTextBytes(raw []byte, text, encoding string) ([]byte, error) {
	invalid := errors.New("无法按所选编码编辑此文本，请下载后检查文件")
	if strings.ContainsRune(text, 0) || !utf8.ValidString(text) {
		return nil, invalid
	}
	if encoding == "" || encoding == "utf-8" {
		if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
			return nil, invalid
		}
		return []byte(text), nil
	}
	var order interface {
		binary.ByteOrder
		binary.AppendByteOrder
	}
	switch encoding {
	case "utf-16le":
		order = binary.LittleEndian
	case "utf-16be":
		order = binary.BigEndian
	default:
		return nil, invalid
	}
	if len(raw)%2 != 0 {
		return nil, invalid
	}
	data := []byte{}
	if len(raw) >= 2 && order.Uint16(raw) == 0xfeff {
		data = append(data, raw[:2]...)
		raw = raw[2:]
	}
	for i := 0; i < len(raw); i += 2 {
		v := rune(order.Uint16(raw[i:]))
		if v == 0 || v == 0xfffe {
			return nil, invalid
		}
		if utf16.IsSurrogate(v) {
			if i+4 > len(raw) || utf16.DecodeRune(v, rune(order.Uint16(raw[i+2:]))) == utf8.RuneError {
				return nil, invalid
			}
			i += 2
		}
	}
	for _, v := range utf16.Encode([]rune(text)) {
		data = order.AppendUint16(data, v)
	}
	return data, nil
}

func (s *Service) libraryText(id string, v, m M) (M, error) {
	text, ok := m["text"].(string)
	if !ok || len(text) > 5_000_000 {
		return nil, errors.New("请选择不超过 5 MB 的 UTF-8 或 UTF-16 文本")
	}
	if expected := str(m, "fingerprint"); expected != "" && expected != str(v, "fingerprint") {
		return nil, projectConflict
	}
	dir, e := s.libraryDir("uploads", false)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	f, e := openWorkspaceFile(dir, id)
	if e != nil {
		return nil, e
	}
	b, e := io.ReadAll(io.LimitReader(f, 5_000_001))
	f.Close()
	if e != nil || len(b) > 5_000_000 {
		return nil, errors.New("原文件过大或无法读取")
	}
	updated, e := libraryTextBytes(b, text, str(m, "encoding"))
	if e != nil {
		return nil, e
	}
	if len(updated) > 5_000_000 {
		return nil, errors.New("编码后文件超过 5 MB")
	}
	old := ".bqtrain-" + randomID() + ".tmp"
	if e = dir.Link(id, old); e != nil {
		return nil, e
	}
	backup := true
	defer func() {
		if backup {
			dir.Remove(old)
		}
	}()
	if _, e = writeWorkspaceFile(dir, id, bytes.NewReader(updated), 5_000_000, str(v, "fingerprint")); e != nil {
		return nil, e
	}
	result, e := s.db.Exec("UPDATE library_uploads SET size_bytes=?,updated_at=? WHERE id=?", len(updated), now(), id)
	if e == nil {
		if n, _ := result.RowsAffected(); n != 1 {
			e = projectConflict
		}
	}
	if e != nil {
		if err := dir.Rename(old, id); err != nil {
			backup = false
			return nil, errors.Join(e, err, fmt.Errorf("原文件备份仍在 %s", join(dir.Name(), old)))
		}
		return nil, e
	}
	info, e := dir.Lstat(id)
	if e != nil {
		return nil, e
	}
	return M{"ok": true, "fingerprint": workspaceFingerprint(info), "sizeBytes": info.Size()}, nil
}

func removeAttachment(tx *sql.Tx, v M) error {
	var raw string
	if e := tx.QueryRow("SELECT attachments_json FROM chat_messages WHERE id=?", v["messageId"]).Scan(&raw); e != nil {
		return e
	}
	var items []json.RawMessage
	if json.Unmarshal([]byte(raw), &items) != nil {
		return os.ErrNotExist
	}
	for i, entry := range items {
		var a struct{ ID string }
		if json.Unmarshal(entry, &a) == nil && a.ID == v["attachmentId"] {
			_, e := tx.Exec("UPDATE chat_messages SET attachments_json=? WHERE id=?", encode(append(items[:i], items[i+1:]...)), v["messageId"])
			return e
		}
	}
	return os.ErrNotExist
}

func (s *Service) deleteLibraryItem(v, m M) (M, error) {
	id := str(v, "id")
	kind, ref := libraryRef(id)
	if wanted := str(m, "fingerprint"); (wanted != "" || kind == "sandbox") && wanted != str(v, "fingerprint") {
		return nil, projectConflict
	}
	var dir *os.Root
	var path, tmp string
	switch kind {
	case "image", "audio", "video":
		if e := s.deleteMedia(kind, ref); e != nil {
			return nil, e
		}
	case "upload", "sandbox":
		if kind == "sandbox" {
			session, _, e := splitLibraryRef(ref)
			if e != nil {
				return nil, e
			}
			if project, ok := strings.CutPrefix(session, "project-"); ok {
				p, e := readProject(s.db, project)
				if e != nil {
					return nil, e
				}
				if p["archived"] == true {
					return nil, errors.New("请先恢复该项目")
				}
			}
		}
		root, name, e := s.libraryFileRoot(kind, ref)
		if e != nil {
			return nil, e
		}
		defer root.Close()
		dir, path, e = workspaceParent(root, name)
		if e != nil {
			return nil, e
		}
		defer dir.Close()
		tmp = ".bqtrain-" + randomID() + ".deleting"
		if e = dir.Rename(path, tmp); e != nil {
			return nil, e
		}
		info, e := dir.Lstat(tmp)
		if e != nil || !info.Mode().IsRegular() || workspaceFingerprint(info) != str(v, "fingerprint") {
			dir.Rename(tmp, path)
			return nil, projectConflict
		}
	case "attachment":
	case "dataset":
		return nil, errors.New("请在数据集页面管理副本")
	default:
		return nil, errors.New("请在模型库管理训练和导出文件")
	}
	committed := false
	defer func() {
		if !committed && dir != nil {
			dir.Rename(tmp, path)
		}
	}()
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if kind == "upload" {
		if _, e = tx.Exec("DELETE FROM library_uploads WHERE id=?", ref); e != nil {
			return nil, e
		}
	}
	if kind == "attachment" {
		if e = removeAttachment(tx, v); e != nil {
			return nil, e
		}
	}
	if _, e = tx.Exec("DELETE FROM library_entries WHERE item_id=?", id); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	committed = true
	if dir != nil {
		if e = dir.Remove(tmp); e != nil {
			return nil, e
		}
	}
	return M{"ok": true}, nil
}

func (s *Service) libraryStream(w http.ResponseWriter, r *http.Request, id, op string) (any, error) {
	s.workspace.library.Lock()
	v, e := s.libraryItem(r.Context(), id)
	var src io.ReadSeeker
	if e == nil {
		src, e = s.openLibraryItem(v)
	}
	s.workspace.library.Unlock()
	if e != nil {
		return nil, e
	}
	if f, ok := src.(io.Closer); ok {
		defer f.Close()
	}
	if op == "items/thumbnail" {
		if !strings.HasPrefix(str(v, "contentType"), "image/") {
			return nil, os.ErrNotExist
		}
		s.workspace.thumbnails.Lock()
		b, e := mediaThumb(src, 320)
		s.workspace.thumbnails.Unlock()
		if e != nil {
			return nil, e
		}
		return serveWorkspaceFile(w, r, bytes.NewReader(b), "preview.jpg", "image/jpeg", true)
	}
	return serveWorkspaceFile(w, r, src, str(v, "fileName"), str(v, "contentType"), op == "items/stream")
}

func (s *Service) libraryUseItem(r *http.Request, op string, m, v M) (any, error) {
	src, e := s.openLibraryItem(v)
	if e != nil {
		return nil, e
	}
	if f, ok := src.(io.Closer); ok {
		defer f.Close()
	}
	if op == "items/reveal" {
		if file, ok := src.(*os.File); ok {
			return revealLibrary(r.Context(), file.Name(), true)
		}
		return nil, errors.New("此附件保存在对话中，可另存为本机文件")
	}
	kind, ref := libraryRef(str(v, "id"))
	name := str(v, "fileName")
	folder := "files"
	if info, ok := mediaAreas[kind]; ok {
		folder = info.location
		name = ref + info.ext
	} else {
		name = strings.TrimLeft(filepath.Base(strings.ReplaceAll(name, "\\", "/")), ".")
		if !workspaceBaseName(name) {
			return nil, errors.New("此文件名不可用于项目")
		}
		ext := filepath.Ext(name)
		prefix := strings.TrimSuffix(name, ext)
		suffix := libraryCopyID(str(v, "id"))
		name = prefix + "-" + suffix + ext
	}
	return s.copyToProject(str(m, "projectId"), folder, name, src)
}

func (s *Service) libraryHTTP(w http.ResponseWriter, r *http.Request, path string, m M) (any, error) {
	read := r.Method == "GET" || r.Method == "HEAD"
	id := str(m, "id")
	if read {
		id = r.URL.Query().Get("id")
	}
	parts := strings.Split(path, "/")
	if len(parts) == 3 && parts[0] == "uploads" && uploadKey.MatchString(parts[1]) {
		id = "upload:" + parts[1]
		if parts[2] == "file" && read {
			path = "items/download"
		}
	}
	if read && (path == "items/stream" || path == "items/thumbnail" || path == "items/download") {
		return s.libraryStream(w, r, id, path)
	}
	s.workspace.library.Lock()
	defer s.workspace.library.Unlock()
	if !s.owner() {
		return nil, noAccess
	}
	switch {
	case read && (path == "" || path == "items" || path == "favorites"):
		return s.libraryList(r.Context(), path == "favorites")
	case path == "uploads" && r.Method == "POST":
		return s.libraryUpload(w, r)
	case path == "locations" && read:
		return s.locations()
	case path == "locations/move" && r.Method == "POST":
		return s.moveLibrary(r.Context(), m)
	case path == "locations/reveal" && r.Method == "POST":
		dir, e := s.libraryDir(str(m, "key"), true)
		if e != nil {
			return nil, e
		}
		defer dir.Close()
		return revealLibrary(r.Context(), dir.Name(), false)
	case path == "folders" && r.Method == "POST":
		return s.libraryFolder(r.Method, "", m)
	case len(parts) == 2 && parts[0] == "folders" && parts[1] != "" && (r.Method == "PATCH" || r.Method == "DELETE"):
		return s.libraryFolder(r.Method, parts[1], m)
	}
	v, e := s.libraryItem(r.Context(), id)
	if e != nil {
		return nil, e
	}
	switch {
	case len(parts) == 3 && parts[0] == "uploads" && uploadKey.MatchString(parts[1]) && parts[2] == "text" && r.Method == "PUT":
		return s.libraryText(parts[1], v, m)
	case path == "items" && r.Method == "PATCH":
		return s.patchLibraryItem(v, m, false)
	case path == "items/opened" && r.Method == "POST":
		return s.patchLibraryItem(v, m, true)
	case path == "items/delete" && r.Method == "POST":
		return s.deleteLibraryItem(v, m)
	case (path == "items/reveal" || path == "items/project") && r.Method == "POST":
		return s.libraryUseItem(r, path, m, v)
	case path == "items/stream-url" && read:
		return M{"url": "/api/library/items/stream?id=" + url.QueryEscape(id)}, nil
	}
	return nil, errors.New("无效的资源库请求")
}

func libraryCopyID(id string) string {
	digest := sha256.Sum256([]byte(id))
	return fmt.Sprintf("%x", digest[:6])
}
