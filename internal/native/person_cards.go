package native

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"slices"
	"strings"
)

var cardNames = map[string]string{
	"first_mes": "firstMes", "mes_example": "mesExample", "system_prompt": "systemPrompt", "creator_notes": "creatorNotes",
	"alternate_greetings": "alternateGreetings", "character_book": "characterBook", "post_history_instructions": "postHistoryInstructions", "character_version": "characterVersion",
}

var cardText = strings.Fields(
	"name description scenario personality firstMes mesExample creator creatorNotes systemPrompt characterVersion postHistoryInstructions",
)

var portableAssistant = strings.Fields(
	"starters emoji replyLanguage contextMessages thinking thinkingEffort temperature topP topK minP repetitionPenalty presencePenalty",
)

var localAssistant = strings.Fields(
	"preferredModel webSearch webFetch deepResearch codeTools knowledgeBaseId mcpTools mcpServers",
)

// Only declarative fields are portable. A card never selects this workspace's
// provider, project, model, dataset or tools. Avatars are decoded separately.
func portableFields(m M, keys []string) M {
	out := M{}
	for _, k := range keys {
		if m[k] != nil {
			out[k] = m[k]
		}
	}
	return out
}

func exportPerson(m M) M {
	data := M{}
	for _, key := range cardText {
		data[key] = str(m, key)
	}
	for _, key := range []string{"tags", "alternateGreetings"} {
		values := list(m[key])
		if values == nil {
			values = []any{}
		}
		data[key] = values
	}
	if m["characterBook"] != nil {
		data["characterBook"] = m["characterBook"]
	}
	for from, key := range cardNames {
		if data[key] != nil {
			data[from] = data[key]
			delete(data, key)
		}
	}
	ext := portableFields(m, []string{"depthPrompt", "talkativeness"})
	if m["assistant"] != nil {
		ext["assistant"] = portableFields(obj(m["assistant"]), portableAssistant)
	}
	data["extensions"] = M{"bqtrain": ext}
	return M{"spec": "chara_card_v2", "spec_version": "2.0", "data": data}
}

func validatePerson(item M) error {
	if name := strings.TrimSpace(str(item, "name")); name == "" || len([]rune(name)) > 200 {
		return errors.New("请输入不超过 200 字的名称")
	}
	for _, k := range cardText {
		if item[k] == nil {
			continue
		}
		if _, ok := item[k].(string); !ok {
			return fmt.Errorf("角色卡文本字段无效 %s", k)
		}
	}
	stringsOnly := func(v any, max int) bool {
		if v == nil {
			return true
		}
		if a, ok := v.([]string); ok {
			return len(a) <= max
		}
		arr, ok := v.([]any)
		if !ok || len(arr) > max {
			return false
		}
		for _, a := range arr {
			if _, ok := a.(string); !ok {
				return false
			}
		}
		return true
	}
	if !stringsOnly(item["tags"], 500) || !stringsOnly(item["alternateGreetings"], 200) {
		return errors.New("角色标签或开场白格式无效")
	}
	if item["assistant"] != nil {
		a, ok := item["assistant"].(M)
		if !ok || !stringsOnly(a["starters"], 100) || !stringsOnly(a["mcpServers"], 256) {
			return errors.New("助手格式无效")
		}
		for _, key := range strings.Fields("emoji replyLanguage thinkingEffort preferredModel knowledgeBaseId") {
			if a[key] != nil {
				if _, ok := a[key].(string); !ok {
					return fmt.Errorf("无效的助手参数 %s", key)
				}
			}
		}
		for _, key := range strings.Fields("temperature topP topK minP repetitionPenalty presencePenalty contextMessages") {
			if a[key] != nil {
				if _, ok := a[key].(float64); !ok {
					return fmt.Errorf("无效的采样参数 %s", key)
				}
			}
		}
	}
	if item["depthPrompt"] != nil {
		depth := obj(item["depthPrompt"])
		if !slices.Contains([]string{"user", "assistant", "system"}, str(depth, "role")) || num(depth, "depth") < 0 ||
			num(depth, "depth") > 100 {
			return errors.New("角色深度指令格式无效")
		}
	}
	if item["characterBook"] != nil {
		entries, ok := obj(item["characterBook"])["entries"].([]any)
		if !ok || len(entries) > 4096 {
			return errors.New("世界书条目无效或多于 4096 条")
		}
		for _, v := range entries {
			entry := obj(v)
			if _, ok := entry["content"].(string); !ok || !stringsOnly(entry["keys"], 256) ||
				!stringsOnly(entry["secondary_keys"], 256) {
				return errors.New("请检查世界书的关键词与内容")
			}
		}
	}
	if len(encode(item)) > 8<<20 {
		return errors.New("角色卡内容超过 8 MiB")
	}
	return nil
}

func normalizeCard(raw []byte) (M, error) {
	var m M
	if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}), &m) != nil || m == nil {
		return nil, errors.New("角色卡格式无效")
	}
	if data := obj(m["data"]); data["name"] != nil {
		m = data
	}
	for from, to := range cardNames {
		if m[from] != nil {
			m[to] = m[from]
		}
	}
	ext := obj(m["extensions"])
	custom := obj(ext["bqtrain"])
	for _, key := range []string{"talkativeness", "assistant", "depthPrompt"} {
		if custom[key] != nil {
			m[key] = custom[key]
		}
	}
	if m["depthPrompt"] == nil && str(obj(ext["depth_prompt"]), "prompt") != "" {
		d := obj(ext["depth_prompt"])
		if d["role"] == nil {
			d["role"] = "system"
		}
		m["depthPrompt"] = d
	}
	if m["talkativeness"] == nil {
		m["talkativeness"] = ext["talkativeness"]
	}
	result := portableFields(m, cardText)
	maps.Copy(
		result,
		portableFields(m, []string{"tags", "depthPrompt", "alternateGreetings", "characterBook", "talkativeness"}),
	)
	if a, ok := m["assistant"].(M); ok {
		result["assistant"] = portableFields(a, portableAssistant)
	} else if str(m, "instructions") != "" && m["description"] == nil {
		result["description"], result["creatorNotes"], result["assistant"] = m["instructions"], str(m, "summary"), portableFields(m, portableAssistant)
	}
	if e := validatePerson(result); e != nil {
		return nil, e
	}
	return result, nil
}

func cardZip(z *zip.Reader) (M, []byte, error) {
	if len(z.File) > 2048 {
		return nil, nil, errors.New("CHARX 条目过多")
	}
	// Read the card and its declared icon in memory. Nothing is extracted,
	// executed or fetched from a URL embedded in the card.
	read := func(name string, limit int64) ([]byte, error) {
		if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") {
			return nil, errors.New("角色卡资源路径无效")
		}
		f, e := z.Open(name)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		return mediaRead(f, limit)
	}
	raw, e := read("card.json", 8<<20)
	if e != nil {
		return nil, nil, errors.New("缺少有效的 card.json")
	}
	item, e := normalizeCard(raw)
	if e != nil {
		return nil, nil, e
	}
	var envelope M
	_ = json.Unmarshal(raw, &envelope)
	for _, v := range list(obj(envelope["data"])["assets"]) {
		a := obj(v)
		path, embedded := strings.CutPrefix(str(a, "uri"), "embeded://")
		if !embedded || a["type"] != "icon" {
			continue
		}
		icon, e := read(path, 8<<20)
		if e != nil {
			return nil, nil, errors.New("角色卡头像不可用")
		}
		if _, e = decodeMediaImage(icon); e != nil {
			return nil, nil, e
		}
		return item, icon, nil
	}
	return item, nil, nil
}

func readCharacterCard(body io.Reader) (M, []byte, error) {
	raw, e := mediaRead(body, 40<<20)
	if e != nil {
		return nil, nil, e
	}
	if bytes.HasPrefix(raw, []byte("PK")) || bytes.HasPrefix(raw, []byte{0xff, 0xd8, 0xff}) {
		zipFile, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if e != nil {
			return nil, nil, errors.New("CHARX 压缩包无效")
		}
		return cardZip(zipFile)
	}
	var avatar []byte
	if bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) {
		img, e := decodeMediaImage(raw)
		if e != nil {
			return nil, nil, e
		}
		var payload []byte
		for b := raw[8:]; len(b) >= 12; {
			n := int(binary.BigEndian.Uint32(b))
			if n < 0 || n > len(b)-12 {
				break
			}
			if string(b[4:8]) == "tEXt" {
				key, value, ok := bytes.Cut(b[8:8+n], []byte{0})
				if ok && (string(key) == "chara" || string(key) == "ccv3") {
					if crc32.ChecksumIEEE(b[4:8+n]) != binary.BigEndian.Uint32(b[8+n:12+n]) {
						return nil, nil, errors.New("角色卡校验失败")
					}
					payload = value
					if string(key) == "ccv3" {
						break
					}
				}
			}
			b = b[12+n:]
		}
		if len(payload) == 0 || len(payload) > 12<<20 {
			return nil, nil, errors.New("PNG 缺少有效的角色卡")
		}
		raw, e = base64.StdEncoding.DecodeString(string(payload))
		if e != nil {
			return nil, nil, e
		}
		avatar, e = encodeMediaPNG(img)
		if e != nil || len(avatar) > 16<<20 {
			return nil, nil, errors.New("角色卡头像过大")
		}
	}
	if len(raw) > 8<<20 {
		return nil, nil, errors.New("角色卡内容超过 8 MiB")
	}
	item, e := normalizeCard(raw)
	return item, avatar, e
}

func preservePerson(before, after M) {
	for _, key := range []string{"createdAt", "favorite", "model", "voice"} {
		if before[key] != nil {
			after[key] = before[key]
		}
	}
	if a, ok := after["assistant"].(M); ok {
		maps.Copy(a, portableFields(obj(before["assistant"]), localAssistant))
	}
}

func personUsage(db reader, items []M) error {
	stats, e := rows(db, `SELECT json_extract(member.value,'$.characterId') id,COUNT(DISTINCT t.id) chats,
 MAX(COALESCE(t.updated_at,t.created_at)) latest FROM bq_scenes s JOIN chat_threads t ON t.id=s.thread
 JOIN json_each(s.scene,'$.cast') member GROUP BY 1`)
	if e != nil {
		return e
	}
	byID := map[string]M{}
	for _, v := range stats {
		byID[str(v, "id")] = v
	}
	for _, m := range items {
		row := byID[str(m, "id")]
		m["chatCount"], m["lastChatAt"] = num(row, "chats"), row["latest"]
	}
	return nil
}

func (s *Service) personActions(w http.ResponseWriter, r *http.Request, action string, m M) (any, error) {
	if action == "import" && r.Method == "POST" {
		return s.importCards(r)
	}
	ids := list(m["ids"])
	if r.Method == "GET" && action == "export" {
		ids = nil
		for _, id := range r.URL.Query()["id"] {
			ids = append(ids, id)
		}
	} else if r.Method != "POST" || action != "delete" {
		return nil, pass
	}
	if len(ids) == 0 || len(ids) > 256 {
		return nil, errors.New("请选择 1 到 256 张卡片")
	}
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	for i, value := range ids {
		id, _ := value.(string)
		item, e := desktopItem(tx, "characters", id)
		if e != nil {
			return nil, e
		}
		if action == "delete" {
			if _, e = tx.Exec("DELETE FROM bq_items WHERE kind='characters' AND id=?", id); e != nil {
				return nil, e
			}
			continue
		}
		photo, e := personAvatar(tx, id)
		if e != nil {
			return nil, e
		}
		var data bytes.Buffer
		name := fmt.Sprintf("cards/card-%03d", i+1)
		if len(photo) > 0 {
			name += ".png"
			if e = writePersonPNG(&data, item, photo); e != nil {
				return nil, e
			}
		} else {
			name += ".json"
			data.WriteString(encode(exportPerson(item)))
		}
		if archive.Len()+data.Len() > 128<<20 {
			return nil, errors.New("卡片归档过大，请分批导出")
		}
		target, e := writer.Create(name)
		if e != nil {
			return nil, e
		}
		if _, e = target.Write(data.Bytes()); e != nil {
			return nil, e
		}
	}
	if action == "delete" {
		return M{"deleted": len(ids)}, tx.Commit()
	}
	if e = writer.Close(); e != nil {
		return nil, e
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Write(archive.Bytes())
	return nil, sent
}

func personAvatar(tx *sql.Tx, id string) ([]byte, error) {
	var photo []byte
	e := tx.QueryRow("SELECT avatar FROM bq_items WHERE kind='characters' AND id=?", id).Scan(&photo)
	return photo, e
}

func (s *Service) importCards(r *http.Request) (M, error) {
	raw, e := mediaRead(r.Body, 128<<20)
	if e != nil {
		return nil, e
	}
	archive, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if e != nil || len(archive.File) > 1024 {
		return nil, errors.New("角色卡归档无效")
	}
	type entry struct {
		card  M
		image []byte
	}
	cards := []entry{}
	var size uint64
	var stored int
	for _, file := range archive.File {
		name := strings.ToLower(file.Name)
		if !strings.HasSuffix(name, ".png") && !strings.HasSuffix(name, ".json") && !strings.HasSuffix(name, ".charx") {
			continue
		}
		if !fs.ValidPath(file.Name) || !file.Mode().IsRegular() || file.UncompressedSize64 > 40<<20 || len(cards) >= 256 {
			return nil, errors.New("角色卡数量或大小超过限制")
		}
		size += file.UncompressedSize64
		if size > 128<<20 {
			return nil, errors.New("解压内容过大，请分批导入")
		}
		reader, e := file.Open()
		if e != nil {
			return nil, e
		}
		item, avatar, e := readCharacterCard(reader)
		reader.Close()
		if e != nil {
			return nil, fmt.Errorf("无法导入 %s，%w", file.Name, e)
		}
		stored += len(avatar) + len(encode(item))
		if stored > 128<<20 {
			return nil, errors.New("卡片与头像过大，请分批导入")
		}
		cards = append(cards, entry{item, avatar})
	}
	if len(cards) == 0 {
		return nil, errors.New("未找到卡片")
	}
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	for _, entry := range cards {
		id := randomID()
		if len(entry.image) > 0 {
			entry.card["hasAvatar"], entry.card["avatarRev"] = true, now()
		}
		if e = putItem(tx, "characters", id, entry.card); e != nil {
			return nil, e
		}
		if len(entry.image) > 0 {
			if _, e = tx.Exec("UPDATE bq_items SET avatar=? WHERE kind='characters' AND id=?", entry.image, id); e != nil {
				return nil, e
			}
		}
	}
	return M{"imported": len(cards)}, tx.Commit()
}
