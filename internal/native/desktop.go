package native

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

func (s *Service) initDesktop() error {
	_, e := s.db.Exec(`
 CREATE TABLE IF NOT EXISTS bq_items(kind TEXT NOT NULL, id TEXT NOT NULL, item TEXT NOT NULL, avatar BLOB, updated INTEGER NOT NULL, PRIMARY KEY(kind,id));
 CREATE TABLE IF NOT EXISTS bq_scenes(thread TEXT PRIMARY KEY REFERENCES chat_threads(id) ON DELETE CASCADE, scene TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS bq_api_keys(id INTEGER PRIMARY KEY, digest BLOB UNIQUE NOT NULL, prefix TEXT NOT NULL, name TEXT NOT NULL, created TEXT NOT NULL, expires TEXT, last_used TEXT);
 CREATE TABLE IF NOT EXISTS bq_api_members(id TEXT PRIMARY KEY,name TEXT NOT NULL COLLATE NOCASE UNIQUE,active INTEGER NOT NULL DEFAULT 1,models TEXT NOT NULL,created INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS bq_member_keys(key_id INTEGER PRIMARY KEY REFERENCES bq_api_keys(id) ON DELETE CASCADE, member_id TEXT NOT NULL REFERENCES bq_api_members(id) ON DELETE RESTRICT);
 CREATE INDEX IF NOT EXISTS bq_member_keys_index ON bq_member_keys(member_id);
 CREATE TABLE IF NOT EXISTS bq_api_admin(key_id INTEGER PRIMARY KEY REFERENCES bq_api_keys(id) ON DELETE CASCADE);
 CREATE TABLE IF NOT EXISTS bq_api_grants(key_id INTEGER PRIMARY KEY REFERENCES bq_api_keys(id) ON DELETE CASCADE, models TEXT NOT NULL);
 ` + signInSchema + chatQueueSchema + rewindSchema + profileSchema + panelSchema + appearanceSchema)
	return e
}
func desktopPath(p string) bool {
	for _, root := range []string{"settings/appearance", "settings/profile", "settings/imports", "computer", "browser", "resources", "characters", "prompts", "skills", "settings/translate-history", "settings/caches", "auth/api-keys", "auth/accounts", "inference/monitor", "chat/attachments", "chat/research-runs"} {
		if p == root || strings.HasPrefix(p, root+"/") {
			return true
		}
	}
	switch p {
	case "settings/shortcuts",
		"chat/translation",
		"chat/detect-language",
		"settings/systemone",
		"settings/systemone/preview",
		"inference/systemone",
		"settings/workbenches",
		"settings/mcp-access",
		"chat/import-files",
		"chat/export",
		"chat/attachment-originals",
		"chat-export/pdf",
		"settings/connection-models",
		"settings/current-date-prompt",
		"settings/chat-memory",
		"settings/chat-system",
		"settings/learned-memory",
		"settings/upload-limit",
		"settings/tool-result-limit",
		"settings/embedding-model",
		"settings/embedding-model/resolve",
		"settings/embedding-model/unload",
		"settings/stt-device":
		return true
	}
	return false
}
func (s *Service) desktopHTTP(w http.ResponseWriter, r *http.Request, p string, m M) (any, error) {
	switch {
	case p == "settings/appearance" || strings.HasPrefix(p, "settings/appearance/"):
		return s.appearanceHTTP(w, r, strings.TrimPrefix(p, "settings/appearance"), m)
	case p == "settings/shortcuts":
		return s.shortcutHTTP(r, m)
	case p == "settings/profile" || strings.HasPrefix(p, "settings/profile/"):
		return s.profileHTTP(w, r, strings.TrimPrefix(p, "settings/profile"), m)
	case p == "settings/imports" || strings.HasPrefix(p, "settings/imports/"):
		return s.historyImportsHTTP(r, strings.TrimPrefix(p, "settings/imports"), m)
	case p == "chat/translation" || p == "chat/detect-language":
		return s.translationHTTP(w, r, p, m)
	case strings.HasPrefix(p, "computer/"):
		return s.computerHTTP(r, strings.TrimPrefix(p, "computer/"), m)
	case p == "browser/save-link":
		return s.savePublicLink(w, r, m)
	case strings.HasPrefix(p, "browser/"):
		return s.browserHTTP(r, p, m)
	case p == "resources" || strings.HasPrefix(p, "resources/"):
		return s.resourceHTTP(r, p, m)
	case strings.HasPrefix(p, "chat/research-runs"):
		return s.researchHTTP(w, r, p, m)
	case strings.HasPrefix(p, "characters"):
		return s.characters(w, r, p, m)
	case strings.HasPrefix(p, "prompts/"):
		return s.prompts(r, p, m)
	case strings.HasPrefix(p, "skills"):
		return s.skills(w, r, p, m)
	case strings.HasPrefix(p, "settings/translate-history"):
		return s.translations(r, p, m)
	case p == "auth/accounts" || strings.HasPrefix(p, "auth/accounts/"):
		return s.accounts(r, p, m)
	case strings.HasPrefix(p, "auth/api-keys") || p == "settings/connection-models":
		return s.apiKeys(r, p, m)
	case strings.HasPrefix(p, "inference/monitor"):
		return s.requestLog(r, p)
	case p == "settings/systemone/preview":
		return s.previewDecision(r, m)
	case p == "settings/systemone":
		return s.systemOneSettings(r, m)
	case p == "inference/systemone" && r.Method == "POST":
		return s.systemOne(r.Context(), m, nil)
	case p == "settings/workbenches":
		return s.workbenches(r, m)
	case p == "settings/mcp-access":
		return s.mcpAccess(r, m)
	case strings.HasPrefix(p, "settings/"):
		return s.desktopSetting(r, p, m)
	case p == "chat-export/pdf" && r.Method == "POST":
		return exportChatPDF(w, m)
	case p == "chat/import-files" && r.Method == "POST":
		return s.chatDocuments(w, r)
	case p == "chat/export" && (r.Method == "GET" || r.Method == "POST"):
		return s.chatArchive(w, r, m)
	case p == "chat/attachment-originals" && r.Method == "POST":
		r.Body = http.MaxBytesReader(w, r.Body, 65<<20)
		file, _, e := r.FormFile("file")
		if e != nil {
			return nil, e
		}
		defer file.Close()
		data, e := mediaRead(file, 64<<20)
		if e != nil {
			return nil, e
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(data))
		dir, e := s.openDataFolder(join(workspaceDir, "chat-originals"), true)
		if e != nil {
			return nil, e
		}
		defer dir.Close()
		out, e := dir.OpenFile(digest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e == nil {
			_, e = out.Write(data)
			e = errors.Join(e, out.Close())
			if e != nil {
				dir.Remove(digest)
			}
		} else if os.IsExist(e) {
			e = nil
		}
		return M{"sha256": digest, "sizeBytes": len(data)}, e
	case strings.HasPrefix(p, "chat/attachments/") && r.Method == "GET":
		parts := strings.Split(p, "/")
		if len(parts) != 5 || parts[4] != "file" {
			return nil, pass
		}
		file, e := s.libraryAttachment(M{"messageId": parts[2], "attachmentId": parts[3]})
		if e != nil {
			return nil, e
		}
		if closer, ok := file.(io.Closer); ok {
			defer closer.Close()
		}
		http.ServeContent(w, r, "attachment", time.Time{}, file)
		return nil, sent
	}
	return nil, pass
}
func desktopItems(db reader, kind string) ([]M, error) {
	v, e := rows(db, "SELECT item AS item_json FROM bq_items WHERE kind=? ORDER BY updated DESC,rowid DESC", kind)
	out := make([]M, 0, len(v))
	for _, r := range v {
		out = append(out, obj(r["item"]))
	}
	return out, e
}
func desktopItem(db reader, kind, id string) (M, error) {
	row, e := one(db, "SELECT item AS item_json FROM bq_items WHERE kind=? AND id=?", kind, id)
	return obj(row["item"]), e
}
func putItem(db writer, kind, id string, item M) error {
	if id == "" || len(id) > 256 || strings.ContainsAny(id, "/\\\x00") {
		return errors.New("无效的条目标识")
	}
	if item["createdAt"] == nil {
		item["createdAt"] = now()
	}
	item["updatedAt"] = now()
	item["id"] = id
	_, e := db.Exec(
		"INSERT INTO bq_items(kind,id,item,updated) VALUES(?,?,?,?) ON CONFLICT(kind,id) DO UPDATE SET item=excluded.item,updated=excluded.updated",
		kind,
		id,
		encode(item),
		now(),
	)
	return e
}
func (s *Service) prompts(r *http.Request, p string, m M) (any, error) {
	kind, id, _ := strings.Cut(strings.TrimPrefix(p, "prompts/"), "/")
	if kind != "entries" && kind != "lists" {
		return nil, pass
	}
	if r.Method == "GET" && id == "" {
		v, e := desktopItems(s.db, kind)
		return M{kind: v}, e
	}
	if r.Method == "DELETE" && id != "" {
		_, e := s.db.Exec("DELETE FROM bq_items WHERE kind=? AND id=?", kind, id)
		return M{"deleted": true}, e
	}
	items := []any{m}
	if r.Method == "POST" && id == "bulk" {
		items = list(m[kind])
	} else if r.Method == "PUT" && id != "" {
		m["id"] = id
	} else {
		return nil, pass
	}
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	for _, v := range items {
		item := obj(v)
		if strings.TrimSpace(str(item, "name")) == "" || kind == "entries" && str(item, "text") == "" ||
			kind == "lists" && len(list(item["items"])) == 0 {
			return nil, errors.New("请填写名称和内容")
		}
		key := str(item, "id")
		if key == "" {
			key = randomID()
		}
		if e = putItem(tx, kind, key, item); e != nil {
			return nil, e
		}
	}
	return m, tx.Commit()
}
func (s *Service) translations(r *http.Request, p string, m M) (M, error) {
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	id := strings.TrimPrefix(strings.TrimPrefix(p, "settings/translate-history"), "/")
	switch r.Method {
	case "DELETE":
		_, e = tx.Exec("DELETE FROM bq_items WHERE kind='translations' AND (?='' OR id=?)", id, id)
	case "POST":
		items := list(m["entries"])
		if id == "" {
			items = []any{m["entry"]}
		}
		for _, v := range list(m["removes"]) {
			if _, e = tx.Exec("DELETE FROM bq_items WHERE kind='translations' AND id=?", v); e != nil {
				return nil, e
			}
		}
		for _, v := range items {
			entry := obj(v)
			if str(entry, "source") == "" || str(entry, "output") == "" {
				return nil, errors.New("译文记录格式错误")
			}
			key := str(entry, "id")
			if key == "" {
				key = randomID()
			}
			if e = putItem(tx, "translations", key, entry); e != nil {
				return nil, e
			}
		}
	case "GET":
	default:
		return nil, pass
	}
	if e != nil {
		return nil, e
	}
	entries, e := desktopItems(tx, "translations")
	if e != nil {
		return nil, e
	}
	return M{"entries": entries}, tx.Commit()
}

var assistantTemplates = []M{
	{
		"id":           "editor",
		"name":         "中文编辑",
		"category":     "写作",
		"emoji":        "✍️",
		"summary":      "润色、校对并说明修改",
		"instructions": "保留原意和事实，改进中文表达，简要说明关键修改。",
		"starters":     []string{"帮我润色一段文字"},
	},
	{
		"id":           "teacher",
		"name":         "学习伙伴",
		"category":     "学习",
		"emoji":        "📖",
		"summary":      "用例子解释知识点",
		"instructions": "从学习者的目标出发，用具体例子讲解，最后给一道练习。",
		"starters":     []string{"带我学一个新概念"},
	},
}

func (s *Service) characters(w http.ResponseWriter, r *http.Request, p string, m M) (any, error) {
	kind := "characters"
	path := strings.TrimPrefix(strings.TrimPrefix(p, kind), "/")
	if path == "preferences" {
		return s.peopleSettings(r, m)
	}
	if path == "chats" || strings.HasPrefix(path, "chats/") {
		return s.scene(r, strings.TrimPrefix(strings.TrimPrefix(path, "chats"), "/"), m)
	}
	if path == "personas" || strings.HasPrefix(path, "personas/") {
		kind = "personas"
		path = strings.TrimPrefix(strings.TrimPrefix(path, kind), "/")
	}
	id, action, _ := strings.Cut(path, "/")
	if id == "batch" && kind == "characters" {
		return s.personActions(w, r, action, m)
	}
	if id == "assistant-templates" {
		if r.Method == "GET" {
			return M{"templates": assistantTemplates}, nil
		}
		for _, v := range assistantTemplates {
			if v["id"] == action {
				m = M{
					"name":        v["name"],
					"description": v["instructions"], "creatorNotes": v["summary"],
					"assistant": M{"starters": v["starters"], "emoji": v["emoji"]},
				}
				id = ""
				action = ""
				break
			}
		}
	}
	if r.Method == "GET" && id == "" {
		items, e := desktopItems(s.db, kind)
		if e == nil && kind == "characters" {
			e = personUsage(s.db, items)
		}
		return M{kind: items}, e
	}
	if r.Method == "GET" && action == "avatar" {
		var blob []byte
		if s.db.QueryRow("SELECT avatar FROM bq_items WHERE kind=? AND id=?", kind, id).Scan(&blob) != nil ||
			len(blob) == 0 {
			return nil, pass
		}
		http.ServeContent(w, r, "avatar", time.Time{}, bytes.NewReader(blob))
		return nil, sent
	}
	if r.Method == "GET" && action == "chats" {
		data, e := rows(
			s.db,
			`SELECT t.id threadId,title,updated_at updatedAt,archived,json_array_length(scene,'$.cast') castSize,
  (SELECT count(*) FROM chat_messages WHERE thread_id=t.id) messageCount
  FROM bq_scenes JOIN chat_threads t ON t.id=thread WHERE EXISTS(SELECT 1 FROM json_each(scene,'$.cast') WHERE json_extract(value,'$.characterId')=?) ORDER BY updated_at DESC`,
			id,
		)
		return M{"chats": data, "hasMore": false}, e
	}
	if action == "" && r.Method == "DELETE" && id != "" {
		_, e := s.db.Exec("DELETE FROM bq_items WHERE kind=? AND id=?", kind, id)
		return M{"deleted": true}, e
	}
	var avatar []byte
	imported := id == "import" || action == "replace"
	if imported && r.Method == "POST" {
		var e error
		m, avatar, e = readCharacterCard(r.Body)
		if e != nil {
			return nil, e
		}
		if id == "import" {
			id = ""
		}
	} else if action == "avatar" && r.Method == "PUT" {
		var e error
		avatar, e = mediaRead(r.Body, 8<<20)
		if e != nil {
			return nil, e
		}
		if _, e = decodeMediaImage(avatar); e != nil {
			return nil, e
		}
	}
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	item := M{}
	if id != "" {
		item, e = desktopItem(tx, kind, id)
		if e != nil {
			return nil, e
		}
		if r.Method == "GET" {
			if action == "export" && r.URL.Query().Get("format") == "png" {
				_ = tx.QueryRow("SELECT avatar FROM bq_items WHERE kind=? AND id=?", kind, id).Scan(&avatar)
				return characterPNG(w, item, avatar)
			}
			if action == "export" {
				return exportPerson(item), nil
			}
			return item, nil
		}
	}
	switch {
	case action == "avatar" && (r.Method == "PUT" || r.Method == "DELETE"):
	case r.Method == "POST" && action == "persona" && kind == "characters":
		avatar, e = personAvatar(tx, id)
		if e != nil {
			return nil, e
		}
		item = M{
			"name":        item["name"],
			"description": strings.TrimSpace(str(item, "description") + "\n" + str(item, "personality")),
			"isDefault":   false,
		}
		kind, id = "personas", ""
	case r.Method == "POST" && action == "duplicate":
		_ = tx.QueryRow("SELECT avatar FROM bq_items WHERE kind=? AND id=?", kind, id).Scan(&avatar)
		id = ""
		item["name"] = str(item, "name") + " 副本"
		item["createdAt"] = now()
	case r.Method == "POST" && id == "" || r.Method == "PATCH" && action == "" || r.Method == "POST" && imported:
		if imported {
			if action == "replace" {
				preservePerson(item, m)
			}
			created := item["createdAt"]
			item = M{}
			if created != nil {
				item["createdAt"] = created
			}
		}
		for _, key := range []string{"id", "createdAt", "updatedAt", "hasAvatar", "avatarRev"} {
			delete(m, key)
		}
		for _, k := range list(m["clear"]) {
			if key, ok := k.(string); ok {
				delete(item, key)
			}
		}
		delete(m, "clear")
		maps.Copy(item, m)
	default:
		return nil, pass
	}
	if id == "" {
		id = randomID()
	}
	if e := validatePerson(item); e != nil {
		return nil, e
	}
	if kind == "personas" && item["isDefault"] == true {
		if _, e = tx.Exec("UPDATE bq_items SET item=json_set(item,'$.isDefault',json('false')) WHERE kind='personas'"); e != nil {
			return nil, e
		}
	}
	updateAvatar := action == "avatar" || imported || len(avatar) > 0
	if updateAvatar {
		item["avatarRev"] = now()
		item["hasAvatar"] = len(avatar) > 0
	}
	if e = putItem(tx, kind, id, item); e != nil {
		return nil, e
	}
	if updateAvatar {
		if _, e = tx.Exec("UPDATE bq_items SET avatar=? WHERE kind=? AND id=?", avatar, kind, id); e != nil {
			return nil, e
		}
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	if imported {
		return M{"character": item, "warnings": []string{}}, nil
	}
	return item, nil
}

func (s *Service) scene(r *http.Request, id string, m M) (any, error) {
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	scene := M{}
	if id != "" {
		var data string
		e = tx.QueryRow("SELECT scene FROM bq_scenes WHERE thread=?", id).Scan(&data)
		if r.Method == "GET" && e == sql.ErrNoRows {
			return nil, nil
		}
		if e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(data), &scene); e != nil {
			return nil, e
		}
		if r.Method == "GET" {
			return scene, nil
		}
	}
	ids := []any{}
	if r.Method == "PUT" && id != "" {
		for _, item := range list(scene["cast"]) {
			key := obj(item)["characterId"]
			if !slices.Contains(list(m["remove"]), key) {
				ids = append(ids, key)
			}
		}
		ids = append(ids, list(m["add"])...)
	} else if r.Method == "POST" && id == "" {
		ids = list(m["characterIds"])
		if e := sceneDefaults(tx, m); e != nil {
			return nil, e
		}
	} else {
		return nil, pass
	}
	if len(ids) == 0 || len(ids) > 16 {
		return nil, errors.New("请选择 1 至 16 个角色")
	}
	if order, ok := m["order"].([]any); ok {
		if len(order) != len(ids) {
			return nil, noAccess
		}
		for _, v := range order {
			key, _ := v.(string)
			if !slices.Contains(ids, any(key)) {
				return nil, noAccess
			}
		}
		ids = order
	}
	cast := []M{}
	seen := map[string]bool{}
	names := []string{}
	first := M{}
	for i, key := range ids {
		uid, _ := key.(string)
		if uid == "" || seen[uid] {
			return nil, errors.New("角色标识无效或已重复")
		}
		seen[uid] = true
		item, e := desktopItem(tx, "characters", uid)
		if e != nil {
			return nil, e
		}
		if first["id"] == nil && obj(m["mute"])[uid] != true {
			first = item
		}
		names = append(names, str(item, "name"))
		cast = append(cast, M{"characterId": uid, "position": i, "muted": obj(m["mute"])[uid] == true})
	}
	if first["id"] == nil {
		return nil, errors.New("至少需要一位可发言的成员")
	}
	if id == "" {
		who, e := sceneUsername(tx, m)
		if e != nil {
			return nil, e
		}
		id = randomID()
		model := obj(first["model"])
		chosen := model["id"]
		if chosen == nil {
			chosen = obj(first["assistant"])["preferredModel"]
		}
		if e = putThread(tx, M{"id": id, "title": strings.Join(names, "、"), "projectId": m["projectId"], "modelType": "base", "modelId": chosen, "modelGgufVariant": model["variant"], "createdAt": now(), "updatedAt": now(), "settings": assistantSettings(first)}); e != nil {
			return nil, e
		}
		greeting, e := greetingText(first, who, m)
		if e != nil {
			return nil, e
		}
		if greeting != "" {
			meta := M{"roleplay": M{"kind": "greeting", "speakerId": first["id"], "speakerName": first["name"]}}
			if e = putMessage(tx, M{"threadId": id, "id": randomID(), "role": "assistant", "createdAt": now(), "content": []M{{"type": "text", "text": greeting}}, "metadata": meta}); e != nil {
				return nil, e
			}
		}
	}
	scene["threadId"] = id
	scene["cast"] = cast
	for _, key := range []string{"personaId", "settings", "userName"} {
		if v, ok := m[key]; ok {
			scene[key] = v
		}
	}
	if _, e = tx.Exec("INSERT OR REPLACE INTO bq_scenes VALUES(?,?)", id, encode(scene)); e != nil {
		return nil, e
	}
	return scene, tx.Commit()
}

func characterPNG(w http.ResponseWriter, item M, avatar []byte) (any, error) {
	var output bytes.Buffer
	if e := writePersonPNG(&output, item, avatar); e != nil {
		return nil, e
	}
	w.Header().Set("Content-Type", "image/png")
	w.Write(output.Bytes())
	return nil, sent
}
func writePersonPNG(w io.Writer, item M, avatar []byte) error {
	img, e := decodeMediaImage(avatar)
	if e != nil {
		bg := image.NewRGBA(image.Rect(0, 0, 128, 128))
		for y := 0; y < 128; y++ {
			for x := 0; x < 128; x++ {
				bg.Set(x, y, color.RGBA{32, 110, 112, 255})
			}
		}
		img = bg
	}
	var buf bytes.Buffer
	if e = png.Encode(&buf, img); e != nil {
		return e
	}
	b := buf.Bytes()
	body := []byte("tEXtchara\x00" + base64.StdEncoding.EncodeToString([]byte(encode(exportPerson(item)))))
	w.Write(b[:len(b)-12])
	binary.Write(w, binary.BigEndian, uint32(len(body)-4))
	w.Write(body)
	binary.Write(w, binary.BigEndian, crc32.ChecksumIEEE(body))
	w.Write(b[len(b)-12:])
	return nil
}
