package native

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const rewindSchema = `
CREATE TABLE IF NOT EXISTS bq_scratch_data(
 thread TEXT REFERENCES chat_threads(id) ON DELETE CASCADE,
 digest TEXT NOT NULL, data BLOB NOT NULL, PRIMARY KEY(thread,digest)
);
CREATE TABLE IF NOT EXISTS bq_scratch_changes(
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 thread TEXT REFERENCES chat_threads(id) ON DELETE CASCADE,
 message TEXT NOT NULL, path TEXT NOT NULL, previous TEXT NOT NULL, current TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS bq_changes_thread ON bq_scratch_changes(thread,seq);
CREATE TABLE IF NOT EXISTS bq_chat_views(
 thread TEXT PRIMARY KEY REFERENCES chat_threads(id) ON DELETE CASCADE,
 tip TEXT NOT NULL DEFAULT '', undo TEXT
);
CREATE TRIGGER IF NOT EXISTS bq_new_tip AFTER INSERT ON chat_messages BEGIN
 DELETE FROM bq_chat_views WHERE thread=NEW.thread_id;
END;
`

const scratchLimit = 4 << 20
const untracked = "?"

type scratchCopy struct {
	digest string
	data   []byte
}

func scratchDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func scratchRead(dir *os.Root, path string) (scratchCopy, string) {
	file, e := openWorkspaceFile(dir, path)
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return scratchCopy{}, ""
		}
		return scratchCopy{digest: untracked}, ""
	}
	defer file.Close()
	info, e := file.Stat()
	if e != nil || info.Size() > scratchLimit {
		return scratchCopy{digest: untracked}, ""
	}
	b, e := io.ReadAll(io.LimitReader(file, scratchLimit+1))
	if e != nil || int64(len(b)) != info.Size() {
		return scratchCopy{digest: untracked}, ""
	}
	return scratchCopy{scratchDigest(b), b}, workspaceFingerprint(info)
}

func scratchTree(dir *os.Root) (map[string]scratchCopy, bool) {
	complete := true
	out := map[string]scratchCopy{}
	var size int
	_ = fs.WalkDir(dir.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			complete = false
			return nil
		}
		if path == "." {
			return nil
		}
		if !projectVisible(d.Name(), false) ||
			d.IsDir() && slices.Contains([]string{"node_modules", "__pycache__", "site-packages", "venv"}, d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if len(out) >= 4096 {
			complete = false
			return fs.SkipAll
		}
		if info, e := d.Info(); e != nil || size+int(info.Size()) > 32<<20 || d.Type()&os.ModeSymlink != 0 {
			out[path] = scratchCopy{digest: untracked}
			return nil
		}
		data, _ := scratchRead(dir, path)
		size += len(data.data)
		out[path] = data
		return nil
	})
	return out, complete
}

// Only changes made inside a thread's scratch folder during an approved tool
// execution are tracked. Never take snapshots of a linked project or host path.
func (s *Service) trackScratch(t toolSpec, dir *os.Root) func() {
	if t.user == "" {
		return func() {}
	}
	var ok bool
	if s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM chat_messages WHERE thread_id=? AND id=? AND role='user')", t.remote, t.user).
		Scan(&ok) !=
		nil ||
		!ok {
		return func() {}
	}
	before, beforeComplete := scratchTree(dir)
	return func() {
		after, afterComplete := scratchTree(dir)
		// Never interpret an incomplete traversal as proof a file did not
		// exist. In particular a rewind must not remove such a file.
		if !beforeComplete {
			for name := range after {
				if _, ok := before[name]; !ok {
					before[name] = scratchCopy{digest: untracked}
				}
			}
		}
		if !afterComplete {
			for name := range before {
				if _, ok := after[name]; !ok {
					after[name] = scratchCopy{digest: untracked}
				}
			}
		}
		if err := s.saveScratch(t.remote, t.user, before, after); err != nil {
			s.log("本次对话文件变更未记录：" + err.Error())
		}
	}
}

func (s *Service) saveScratch(thread, user string, before, after map[string]scratchCopy) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for name := range before {
		if _, ok := after[name]; !ok {
			after[name] = scratchCopy{}
		}
	}
	for name, current := range after {
		previous := before[name]
		if current.digest == previous.digest && current.digest != untracked {
			continue
		}
		for _, file := range []scratchCopy{previous, current} {
			if file.digest != "" && file.digest != untracked {
				if _, e = tx.Exec("INSERT OR IGNORE INTO bq_scratch_data(thread,digest,data) VALUES(?,?,?)", thread, file.digest, file.data); e != nil {
					return e
				}
			}
		}
		if _, e = tx.Exec("INSERT INTO bq_scratch_changes(thread,message,path,previous,current) VALUES(?,?,?,?,?)", thread, user, name, previous.digest, current.digest); e != nil {
			return e
		}
	}
	if _, e = tx.Exec("UPDATE bq_chat_views SET undo=NULL WHERE thread=?", thread); e != nil {
		return e
	}
	return tx.Commit()
}

type fileRestore struct {
	Path   string `json:"path"`
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason,omitempty"`
}
type rewindPlan struct {
	Thread      string        `json:"thread"`
	Tip         string        `json:"tip"`
	Through     string        `json:"through"`
	Mode        string        `json:"mode"`
	Changes     []fileRestore `json:"changes"`
	Count       int           `json:"count"`
	Sequence    int           `json:"sequence"`
	Fingerprint string        `json:"fingerprint"`
}

func (s *Service) planRewind(dir *os.Root, thread string, m M) (rewindPlan, error) {
	p := rewindPlan{
		Thread:  thread,
		Tip:     str(m, "tip"),
		Through: str(m, "through"),
		Mode:    str(m, "mode"),
		Changes: []fileRestore{},
	}
	if !slices.Contains([]string{"both", "files", "conversation"}, p.Mode) {
		return p, errors.New("请选择回退范围")
	}
	all, e := rows(
		s.db,
		"SELECT id,parent_id parentId,role,metadata_json FROM chat_messages WHERE thread_id=?"+ordered,
		thread,
	)
	if e != nil {
		return p, e
	}
	history, e := chatBranch(all, p.Tip)
	if e != nil {
		return p, e
	}
	selected := false
	users := map[string]bool{}
	for _, row := range history {
		if obj(row["metadata"])["generationSettled"] == false {
			return p, errors.New("请等待回复结束")
		}
		if selected {
			p.Count++
		}
		if row["id"] == p.Through {
			selected = true
		}
		if selected && row["role"] == "user" {
			users[str(row, "id")] = true
		}
	}
	if !selected {
		return p, errors.New("请选择当前分支中的消息")
	}
	if p.Mode != "conversation" {
		changes, e := rows(
			s.db,
			"SELECT seq,message,path,previous,current FROM bq_scratch_changes WHERE thread=? ORDER BY seq",
			thread,
		)
		if e != nil {
			return p, e
		}
		files := map[string]fileRestore{}
		for _, change := range changes {
			p.Sequence = num(change, "seq")
			if !users[str(change, "message")] {
				continue
			}
			name := str(change, "path")
			f, ok := files[name]
			if !ok {
				f = fileRestore{Path: name, To: str(change, "previous")}
			} else if f.From != str(change, "previous") {
				f.Reason = "两次工具操作之间文件已变更"
			}
			f.From = str(change, "current")
			if f.To == untracked || f.From == untracked {
				f.Reason = "无法追踪此文件或超过快照限制"
			}
			files[name] = f
		}
		for _, file := range files {
			current, _ := scratchRead(dir, file.Path)
			if current.digest == file.To && file.To != untracked && file.Reason == "" {
				continue
			}
			if current.digest != file.From && file.Reason == "" {
				file.Reason = "文件已被其他操作更改"
			}
			p.Changes = append(p.Changes, file)
		}
		slices.SortFunc(p.Changes, func(a, b fileRestore) int { return strings.Compare(a.Path, b.Path) })
	}
	p.Fingerprint = scratchDigest([]byte(encode(p)))
	return p, nil
}

func applyFileRestore(tx *sql.Tx, root *os.Root, thread string, f fileRestore) error {
	if f.Reason != "" || f.To == untracked || f.From == untracked {
		return noAccess
	}
	current, expected := scratchRead(root, f.Path)
	if current.digest != f.From {
		return projectConflict
	}
	if f.To != "" && f.From == "" {
		for _, name := range strings.Split(filepath.ToSlash(filepath.Dir(f.Path)), "/") {
			if name != "." && !projectVisible(name, false) {
				return noAccess
			}
		}
		if err := cacheDir(root, filepath.Dir(f.Path)); err != nil && filepath.Dir(f.Path) != "." {
			return err
		}
	}
	parent, name, e := workspaceParent(root, f.Path)
	if e != nil {
		return e
	}
	defer parent.Close()
	if f.To == "" {
		st, e := parent.Lstat(name)
		if e != nil || !st.Mode().IsRegular() || workspaceFingerprint(st) != expected {
			return projectConflict
		}
		return parent.Remove(name)
	}
	var data []byte
	if e = tx.QueryRow("SELECT data FROM bq_scratch_data WHERE thread=? AND digest=?", thread, f.To).Scan(&data); e != nil {
		return e
	}
	if scratchDigest(data) != f.To {
		return errors.New("文件快照不完整")
	}
	_, e = writeWorkspaceFile(parent, name, bytes.NewReader(data), scratchLimit, expected)
	return e
}

func (s *Service) rewindChat(r *http.Request, thread string, m M) (any, error) {
	if r.Method != "POST" || !workspaceBaseName(thread) || strings.HasPrefix(thread, "project-") ||
		!scopeExists(s.db, "threads/"+thread) {
		return nil, noAccess
	}
	if r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	lock := &s.workspace.scratch[sha256.Sum256([]byte(thread))[0]%32]
	if !lock.TryLock() {
		return nil, errors.New("文件仍在使用，请等待当前工具完成")
	}
	defer lock.Unlock()
	var running bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM chat_messages WHERE thread_id=? AND json_valid(metadata_json)
 AND json_extract(metadata_json,'$.generationSettled')=0)`, thread).Scan(&running); err != nil || running {
		return nil, errors.New("请等待回复完成")
	}
	if !scopeExists(s.db, "threads/"+thread) {
		return nil, noAccess
	}
	dir, e := s.openDataFolder(join(workspaceDir, "sandbox", thread), true)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	action := str(m, "action")
	var plan rewindPlan
	undo := action == "undo"
	if undo {
		var saved string
		if e = s.db.QueryRow("SELECT undo FROM bq_chat_views WHERE thread=?", thread).Scan(&saved); e != nil ||
			json.Unmarshal([]byte(saved), &plan) != nil ||
			plan.Thread != thread ||
			plan.Fingerprint != str(m, "fingerprint") {
			return nil, errors.New("无法撤销，已有新的对话或文件操作")
		}
	} else {
		plan, e = s.planRewind(dir, thread, m)
		if e != nil {
			return nil, e
		}
		if action == "preview" {
			return plan, nil
		}
		if action != "apply" || str(m, "fingerprint") != plan.Fingerprint {
			return nil, projectConflict
		}
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	reverse := rewindPlan{
		Thread:      thread,
		Mode:        plan.Mode,
		Tip:         plan.Through,
		Through:     plan.Tip,
		Fingerprint: plan.Fingerprint,
	}
	skipped := []string{}
	rollback := func(cause error) error {
		for i := len(reverse.Changes) - 1; i >= 0; i-- {
			if e := applyFileRestore(tx, dir, thread, reverse.Changes[i]); e != nil {
				cause = errors.Join(cause, e)
			}
		}
		return cause
	}
	for _, change := range plan.Changes {
		if change.Reason != "" {
			skipped = append(skipped, change.Path)
			continue
		}
		if e = applyFileRestore(tx, dir, thread, change); e != nil {
			return nil, rollback(e)
		}
		reverse.Changes = append(reverse.Changes, fileRestore{Path: change.Path, From: change.To, To: change.From})
	}
	var backup any
	if !undo {
		backup = encode(reverse)
	}
	newTip := plan.Through
	if plan.Mode == "files" {
		newTip = plan.Tip
	}
	if _, e = tx.Exec(`INSERT INTO bq_chat_views(thread,tip,undo) VALUES(?,?,?)
 ON CONFLICT(thread) DO UPDATE SET tip=excluded.tip,undo=excluded.undo`, thread, newTip, backup); e != nil {
		return nil, rollback(e)
	}
	if e = tx.Commit(); e != nil {
		return nil, fmt.Errorf("文件已处理但对话位置保存失败：%w", e)
	}
	return M{
		"tip":         newTip,
		"restored":    len(reverse.Changes),
		"skipped":     skipped,
		"undo":        !undo,
		"fingerprint": plan.Fingerprint,
	}, nil
}

func (s *Service) chatFiles(r *http.Request, id string) (any, error) {
	if r.Method != "GET" || r.Context().Value(limitedRemoteKey{}) == true || !workspaceBaseName(id) ||
		!scopeExists(s.db, "threads/"+id) {
		return nil, noAccess
	}
	files := []M{}
	attachments, e := s.libraryAttachments("")
	if e != nil {
		return nil, e
	}
	for _, v := range attachments {
		if v["threadId"] == id {
			files = append(files, v)
		}
	}
	dir, err := s.openDataFolder(join(workspaceDir, "sandbox", id), false)
	if os.IsNotExist(err) {
		return M{"files": files}, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	touched := map[string]string{}
	changes, e := rows(s.db, "SELECT path,message FROM bq_scratch_changes WHERE thread=? ORDER BY seq", id)
	if e != nil {
		return nil, e
	}
	for _, row := range changes {
		touched[str(row, "path")] = str(row, "message")
	}
	e = fs.WalkDir(dir.FS(), ".", func(path string, d fs.DirEntry, e error) error {
		if err := r.Context().Err(); err != nil {
			return err
		}
		if path == "." || e != nil {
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
		if len(files) >= 4096 {
			return fs.SkipAll
		}
		info, e := d.Info()
		if e != nil || !info.Mode().IsRegular() {
			return nil
		}
		row := libraryRow("sandbox:"+url.QueryEscape(id)+":"+path, "sandbox", d.Name(), info)
		row["name"], row["messageId"], row["edited"] = path, touched[path], touched[path] != ""
		files = append(files, row)
		return nil
	})
	return M{"files": files}, e
}

func (s *Service) bookmark(r *http.Request, thread string, m M) (any, error) {
	if r.Method == "GET" {
		data, e := rows(s.db, `SELECT t.title,m.id,m.thread_id threadId,m.role,m.created_at createdAt,
      substr(json_extract(m.content_json,'$[0].text'),1,1024) text,json_extract(m.metadata_json,'$.bookmark') bookmark
      FROM chat_messages m JOIN chat_threads t ON m.thread_id=t.id
      WHERE json_valid(m.metadata_json) AND json_extract(m.metadata_json,'$.bookmark')>0
      ORDER BY bookmark DESC LIMIT 2000`)
		return M{"items": data}, e
	}
	if r.Method != "POST" || thread == "" {
		return nil, pass
	}
	stamp := int64(0)
	if m["enabled"] == true {
		stamp = now()
	}
	result, e := s.db.Exec(`UPDATE chat_messages SET metadata_json=json_set(
   CASE WHEN json_type(metadata_json)='object' THEN metadata_json ELSE '{}' END,'$.bookmark',?)
   WHERE id=? AND thread_id=? AND COALESCE(json_extract(metadata_json,'$.generationSettled'),1)<>0`, stamp, str(m, "id"), thread)
	if e != nil {
		return nil, e
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return nil, errors.New("当前消息尚未完成或已被删除")
	}
	return M{"bookmark": stamp}, nil
}
