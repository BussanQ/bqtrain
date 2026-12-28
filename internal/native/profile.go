package native

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"image"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const profileSchema = `
CREATE TABLE IF NOT EXISTS bq_profile_images(kind TEXT PRIMARY KEY,revision TEXT NOT NULL,asset BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS bq_api_usage(account TEXT NOT NULL,bucket INTEGER NOT NULL,model TEXT NOT NULL,
 calls INTEGER NOT NULL,input INTEGER NOT NULL,output INTEGER NOT NULL,cached INTEGER NOT NULL,
 PRIMARY KEY(account,bucket,model)) WITHOUT ROWID;`

// Display preferences belong to one workspace. They are independent of login
// aliases and cannot change the account used for authentication.
func (s *Service) readProfile() (M, error) {
	prefs := M{
		"name":           "",
		"nickname":       "",
		"share_nickname": false,
		"picture":        "default",
		"shape":          "circle",
		"greeting":       "default",
		"text":           "",
		"revision":       "",
	}
	var raw string
	e := s.db.QueryRow("SELECT value_json FROM app_settings WHERE key='bq_profile'").Scan(&raw)
	if e == nil {
		if json.Unmarshal([]byte(raw), &prefs) != nil || prefs == nil {
			return nil, errors.New("个人资料无法读取")
		}
	} else if !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	info, e := rows(s.db, "SELECT kind,revision FROM bq_profile_images")
	if e != nil {
		return nil, e
	}
	for _, asset := range info {
		prefs[str(asset, "kind")+"_rev"] = asset["revision"]
	}
	return prefs, nil
}

func (s *Service) profileHTTP(w http.ResponseWriter, r *http.Request, path string, m M) (any, error) {
	if !s.owner() {
		return nil, noAccess
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if path == "/stats" || path == "/stats/export" {
		if r.Method != "GET" {
			return nil, pass
		}
		return s.profileStatsHTTP(w, r, path == "/stats/export")
	}
	if path == "/avatar" || path == "/greeting" {
		return s.profileImage(w, r, strings.TrimPrefix(path, "/"))
	}
	if path != "" {
		return nil, pass
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	profile, e := s.readProfile()
	if e != nil {
		return nil, e
	}
	if r.Method == "GET" {
		return profile, nil
	}
	if r.Method != "PUT" {
		return nil, pass
	}
	if m["revision"] != profile["revision"] {
		return nil, errors.New("个人资料已更改，请刷新后重试")
	}
	for k, n := range map[string]int{"name": 80, "nickname": 48, "text": 180} {
		if _, ok := m[k]; ok {
			value, ok := m[k].(string)
			if !ok || utf8.RuneCountInString(value) > n || strings.IndexFunc(value, unicode.IsControl) >= 0 {
				return nil, errors.New("显示名称、称呼或问候语过长或包含控制字符")
			}
			profile[k] = strings.TrimSpace(value)
		}
	}
	for k, values := range map[string][]string{
		"picture":  {"default", "none", "upload", "leaf", "moon", "star", "wave", "mountain", "flame"},
		"shape":    {"circle", "rounded", "none"},
		"greeting": {"default", "custom", "hidden"},
	} {
		if _, ok := m[k]; !ok {
			continue
		}
		if !slices.Contains(values, str(m, k)) {
			return nil, errors.New("无效的个人资料选项")
		}
		profile[k] = m[k]
	}
	if v, ok := m["share_nickname"].(bool); ok {
		profile["share_nickname"] = v
	}
	if profile["picture"] == "upload" && profile["avatar_rev"] == nil {
		return nil, errors.New("请先上传头像")
	}
	delete(profile, "avatar_rev")
	delete(profile, "greeting_rev")
	profile["revision"] = randomID()
	if e = s.set("bq_profile", profile); e != nil {
		return nil, e
	}
	return s.readProfile()
}

func (s *Service) profileImage(w http.ResponseWriter, r *http.Request, kind string) (any, error) {
	if r.Method == "GET" {
		var b []byte
		if s.db.QueryRowContext(r.Context(), "SELECT asset FROM bq_profile_images WHERE kind=?", kind).Scan(&b) != nil {
			return nil, errors.New("没有此图片")
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, kind+".png", time.Time{}, bytes.NewReader(b))
		return nil, sent
	}
	if r.Method != "PUT" && r.Method != "DELETE" {
		return nil, pass
	}
	var data []byte
	var err error
	if r.Method == "PUT" {
		data, err = profilePNG(r, kind)
		if err != nil {
			return nil, err
		}
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	profile, e := s.readProfile()
	if e != nil {
		return nil, e
	}
	if r.URL.Query().Get("revision") != str(profile, "revision") {
		return nil, errors.New("图片已更改，请刷新后再试")
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	delete(profile, "avatar_rev")
	delete(profile, "greeting_rev")
	rev := randomID()
	profile["revision"] = rev
	if data != nil {
		_, e = tx.Exec("INSERT OR REPLACE INTO bq_profile_images(kind,revision,asset) VALUES(?,?,?)", kind, rev, data)
		if kind == "avatar" {
			profile["picture"] = "upload"
		} else {
			profile["greeting"] = "custom"
		}
	} else {
		_, e = tx.Exec("DELETE FROM bq_profile_images WHERE kind=?", kind)
		if kind == "avatar" && profile["picture"] == "upload" {
			profile["picture"] = "none"
		}
	}
	if e != nil {
		return nil, e
	}
	if _, e = tx.Exec("INSERT OR REPLACE INTO app_settings(key,value_json,updated_at) VALUES('bq_profile',?,datetime('now'))", encode(profile)); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	return s.readProfile()
}

// Re-encoding drops metadata and appended non-image data. Only a static frame
// is stored so animated uploads cannot monopolize the conversation view.
func profilePNG(r *http.Request, kind string) ([]byte, error) {
	bad := errors.New("请选择 10 MiB 以内的 PNG、JPEG、WebP 或 GIF 图片")
	b, err := mediaRead(r.Body, 10<<20)
	if err != nil {
		return nil, bad
	}
	cfg, format, e := image.DecodeConfig(bytes.NewReader(b))
	if e != nil || !slices.Contains([]string{"png", "jpeg", "gif", "webp"}, format) ||
		int64(cfg.Width)*int64(cfg.Height) > 20000000 {
		return nil, bad
	}
	img, e := decodeMediaImage(b)
	if e != nil {
		return nil, bad
	}
	maxSize := 512
	if kind == "greeting" {
		maxSize = 1200
	}
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	if n := max(width, height); n > maxSize {
		img = resizeMedia(img, max(1, width*maxSize/n), max(1, height*maxSize/n))
	}
	if errors.Is(r.Context().Err(), context.Canceled) {
		return nil, r.Context().Err()
	}
	return encodeMediaPNG(img)
}
