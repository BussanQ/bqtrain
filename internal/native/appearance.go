package native

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"bqtrain/internal/transfer"
)

const appearanceSchema = `
 CREATE TABLE IF NOT EXISTS bq_appearance(slot INTEGER PRIMARY KEY,revision TEXT NOT NULL,style_json TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS bq_style_assets(slot INTEGER NOT NULL,id TEXT NOT NULL,kind TEXT NOT NULL,name TEXT NOT NULL,media TEXT NOT NULL,data BLOB NOT NULL,PRIMARY KEY(slot,id));`

const themeCode = "BQTHEME1."
const maxThemeSize = 24 << 20

var errTheme = errors.New("主题文件无效。请选择 BQTrain 主题 JSON 或粘贴主题代码")
var themeConflict = errors.New("外观设置已改变，请重新加载后再试")
var allowedColor = regexp.MustCompile(`^#[a-fA-F0-9]{6}$`)
var installedFontName = regexp.MustCompile(`^[\p{L}\p{M}\p{N} ._-]{1,120}$`)
var fontAssetID = regexp.MustCompile(`^[a-f0-9]{32}$`)
var styleModes = map[string][]string{
	"theme":          {"system", "light", "dark"},
	"accent":         {"teal", "ocean", "indigo", "clay", "berry", "gold", "winter", "forest", "mono"},
	"width":          {"standard", "wide", "full"},
	"attachments":    {"auto", "list", "chips"},
	"background_fit": {"cover", "contain", "tile"},
	"season_pack":    {"auto", "cedar", "embers", "glacier", "night"},
}
var styleLimits = map[string][3]int{
	"scale": {80, 150, 100}, "size": {12, 20, 14}, "chat_size": {12, 25, 15}, "code_size": {10, 24, 14},
	"contrast": {80, 140, 100}, "opacity": {0, 100, 22}, "blur": {0, 28, 0}, "glass": {0, 90, 0},
}
var styleFlags = map[string]bool{
	"compact": false, "sidebar_custom": false, "menu_custom": false,
	"smooth": true, "outline": false, "reduced_motion": false, "pointer": true,
	"line_numbers": false, "wrap": false, "ligatures": true, "background": false, "seasonal": false,
	"season_greeting": true, "season_snow": true, "season_embers": false, "season_lights": true, "season_frost": true, "season_link": true,
}
var fontOptions = []string{"ui_font", "heading_font", "chat_font", "code_font"}

var colorOptions = []string{
	"light_accent",
	"light_background",
	"light_foreground",
	"dark_accent",
	"dark_background",
	"dark_foreground",
}
var layoutOptions = []string{"sidebar", "menu", "sidebar_custom", "menu_custom", "compact"}

var navItems = []string{
	"chat",
	"projects",
	"media",
	"library",
	"models",
	"data",
	"train",
	"tasks",
	"monitor",
	"knowledge",
	"translate",
	"assistants",
	"characters",
	"prompts",
	"connectors",
	"skills",
	"requests",
}

var personalItems = []string{
	"profile",
	"appearance",
	"theme",
	"shortcuts",
	"transfer",
	"accounts",
	"settings",
	"diagnostics",
	"logout",
}

func styleDefaults() M {
	out := M{"sidebar": []any{}, "menu": []any{}}
	for name, choices := range styleModes {
		out[name] = choices[0]
	}
	for name, limits := range styleLimits {
		out[name] = limits[2]
	}
	for name, defaultOn := range styleFlags {
		out[name] = defaultOn
	}
	for _, name := range colorOptions {
		out[name] = ""
	}
	for _, name := range fontOptions {
		out[name] = "default"
	}
	return out
}

func validStyleValue(k string, v any) bool {
	if choices := styleModes[k]; choices != nil {
		name, ok := v.(string)
		return ok && slices.Contains(choices, name)
	}
	if _, known := styleFlags[k]; known {
		_, ok := v.(bool)
		return ok
	}
	if limits, ok := styleLimits[k]; ok {
		n, ok := v.(float64)
		return ok && n == float64(int(n)) && n >= float64(limits[0]) && n <= float64(limits[1])
	}
	if slices.Contains(colorOptions, k) {
		color, ok := v.(string)
		return ok && (color == "" || allowedColor.MatchString(color))
	}
	if slices.Contains(fontOptions, k) {
		font, ok := v.(string)
		return ok &&
			(slices.Contains([]string{"default", "system", "serif", "sans", "mono", "go", "gobold", "gomono"}, font) ||
				strings.HasPrefix(font, "device:") && installedFontName.MatchString(strings.TrimPrefix(font, "device:")) ||
				strings.HasPrefix(font, "asset:") && fontAssetID.MatchString(strings.TrimPrefix(font, "asset:")))
	}
	if k == "sidebar" || k == "menu" {
		options := navItems
		if k == "menu" {
			options = personalItems
		}
		values, ok := v.([]any)
		if !ok || len(values) > len(options) {
			return false
		}
		seen := map[string]bool{}
		for _, value := range values {
			name, ok := value.(string)
			if !ok || seen[name] || !slices.Contains(options, name) {
				return false
			}
			seen[name] = true
		}
		return true
	}
	return false
}

func readAppearance(db reader) (M, error) {
	settings := styleDefaults()
	rev := ""
	docs, e := rows(db, "SELECT slot,revision,style_json FROM bq_appearance")
	if e != nil {
		return nil, e
	}
	undo := false
	for _, doc := range docs {
		if num(doc, "slot") == 1 {
			undo = true
			continue
		}
		rev = str(doc, "revision")
		for k, v := range obj(doc["style"]) {
			if validStyleValue(k, v) {
				settings[k] = v
			}
		}
	}
	assets, e := rows(
		db,
		"SELECT id,kind,name,media,length(data) AS bytes FROM bq_style_assets WHERE slot=0 ORDER BY kind,name,id",
	)
	if e != nil {
		return nil, e
	}
	return M{"revision": rev, "settings": settings, "assets": assets, "undo": undo}, nil
}
func writeAppearance(tx *sql.Tx, settings M) error {
	_, e := tx.Exec(
		"INSERT OR REPLACE INTO bq_appearance(slot,revision,style_json) VALUES(0,?,?)",
		randomID(),
		encode(settings),
	)
	return e
}
func copyStyleSlot(tx *sql.Tx, src, dst int) error {
	if _, e := tx.Exec("DELETE FROM bq_style_assets WHERE slot=?", dst); e != nil {
		return e
	}
	if _, e := tx.Exec("DELETE FROM bq_appearance WHERE slot=?", dst); e != nil {
		return e
	}
	if _, e := tx.Exec("INSERT INTO bq_style_assets SELECT ?,id,kind,name,media,data FROM bq_style_assets WHERE slot=?", dst, src); e != nil {
		return e
	}
	_, e := tx.Exec("INSERT INTO bq_appearance SELECT ?,revision,style_json FROM bq_appearance WHERE slot=?", dst, src)
	return e
}

func (s *Service) appearanceHTTP(w http.ResponseWriter, r *http.Request, path string, m M) (any, error) {
	if !s.owner() {
		return nil, noAccess
	}
	w.Header().Set("Cache-Control", "private, no-store")
	q := r.URL.Query()
	if path == "/asset" && r.Method == "GET" {
		var content []byte
		var mime string
		key := q.Get("id")
		if font := bundledFont(key); font != nil {
			content, mime = font, "font/ttf"
		} else if !fontAssetID.MatchString(key) || s.db.QueryRowContext(r.Context(), "SELECT data,media FROM bq_style_assets WHERE slot=0 AND id=?", key).Scan(&content, &mime) != nil {
			return nil, errors.New("字体或背景图片不存在")
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, "asset", time.Time{}, bytes.NewReader(content))
		return nil, sent
	}
	if path == "/fonts" && r.Method == "POST" {
		if !location(r.Context()).Desktop || location(r.Context()).Remote || s.member != nil || m["confirmed"] != true {
			return nil, noAccess
		}
		return M{"families": deviceFonts(r.Context())}, nil
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	current, e := readAppearance(s.db)
	if e != nil {
		return nil, e
	}
	if path == "" && r.Method == "GET" {
		current["defaults"] = styleDefaults()
		return current, nil
	}
	if path == "/export" && r.Method == "GET" {
		return s.exportAppearance(r, current)
	}
	var asset themeAsset
	var review *themeReview
	revision := str(m, "revision")
	if path == "/asset" {
		revision = q.Get("revision")
		if r.Method == "POST" {
			data, e := io.ReadAll(io.LimitReader(r.Body, (10<<20)+1))
			if e != nil || len(data) > 10<<20 {
				return nil, errors.New("资源过大或读取中断")
			}
			asset, e = prepareStyleAsset(q.Get("kind"), q.Get("name"), data)
			if e != nil {
				return nil, e
			}
		}
	}
	if revision != current["revision"] {
		return nil, themeConflict
	}
	if (path == "/review" || path == "/import") && r.Method == "POST" {
		review, e = reviewTheme(current, m)
		if e != nil {
			return nil, e
		}
		if path == "/review" {
			return review, nil
		}
		if m["confirmed"] != true || m["stamp"] != review.Stamp {
			return nil, themeConflict
		}
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	settings := obj(current["settings"])
	if current["revision"] == "" {
		if e = writeAppearance(tx, settings); e != nil {
			return nil, e
		}
	}
	if path != "/undo" {
		if e = copyStyleSlot(tx, 0, 1); e != nil {
			return nil, e
		}
	}
	switch {
	case path == "" && r.Method == "PUT":
		if len(obj(m["settings"])) == 0 {
			return nil, errTheme
		}
		for k, v := range obj(m["settings"]) {
			if !validStyleValue(k, v) {
				return nil, fmt.Errorf("无效的外观设置 %s", transfer.Short(k, 80))
			}
			settings[k] = v
		}
	case path == "/asset" && r.Method == "POST":
		if e = storeThemeAsset(tx, asset); e != nil {
			return nil, e
		}
		if asset.Kind == "background" {
			settings["background"] = true
		}
	case path == "/asset" && r.Method == "DELETE":
		key := q.Get("id")
		if !fontAssetID.MatchString(key) {
			return nil, errTheme
		}
		var kind string
		if e = tx.QueryRow("SELECT kind FROM bq_style_assets WHERE slot=0 AND id=?", key).Scan(&kind); e != nil {
			return nil, errors.New("资源不存在")
		}
		if _, e = tx.Exec("DELETE FROM bq_style_assets WHERE slot=0 AND id=?", key); e != nil {
			return nil, e
		}
		for _, k := range fontOptions {
			if settings[k] == "asset:"+key {
				settings[k] = "default"
			}
		}
		if kind == "background" {
			settings["background"] = false
		}
	case path == "/import" && review != nil:
		for _, file := range review.files {
			if e = storeThemeAsset(tx, file); e != nil {
				return nil, e
			}
		}
		settings = review.Settings
	case path == "/undo" && r.Method == "POST" && current["undo"] == true:
		if e = copyStyleSlot(tx, 1, 0); e != nil {
			return nil, e
		}
		doc, e := one(tx, "SELECT style_json FROM bq_appearance WHERE slot=0")
		if e != nil {
			return nil, e
		}
		settings = obj(doc["style"])
		if _, e = tx.Exec("DELETE FROM bq_style_assets WHERE slot=1; DELETE FROM bq_appearance WHERE slot=1"); e != nil {
			return nil, e
		}
	case path == "/reset" && r.Method == "POST" && m["confirmed"] == true:
		settings = styleDefaults()
	default:
		return nil, pass
	}
	if err := checkStyleAssets(tx, settings); err != nil {
		return nil, err
	}
	if e = writeAppearance(tx, settings); e != nil {
		return nil, e
	}
	if !s.owner() {
		return nil, noAccess
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	next, e := readAppearance(s.db)
	if e == nil {
		next["defaults"] = styleDefaults()
	}
	return next, e
}

type themeDocument struct {
	Format   string       `json:"format"`
	Version  int          `json:"version"`
	Name     string       `json:"name"`
	Settings M            `json:"settings"`
	Assets   []themeAsset `json:"assets,omitempty"`
}
type themeReview struct {
	Name     string   `json:"name"`
	Warnings []string `json:"warnings"`
	Changes  []string `json:"changes"`
	Settings M        `json:"settings"`
	Stamp    string   `json:"stamp"`
	files    []themeAsset
}

func (s *Service) exportAppearance(r *http.Request, current M) (any, error) {
	q := r.URL.Query()
	name := transfer.Short(q.Get("name"), 80)
	if name == "" {
		name = "BQTrain"
	}
	doc := themeDocument{Format: "bqtrain-theme", Version: 1, Name: name, Settings: obj(current["settings"])}
	if q.Get("layout") != "true" {
		for _, k := range layoutOptions {
			delete(doc.Settings, k)
		}
	}
	if q.Get("assets") == "true" {
		if q.Get("code") == "true" {
			return nil, errors.New("包含图片或字体的主题请导出为文件")
		}
		files, e := rows(s.db, "SELECT id,kind,name,data FROM bq_style_assets WHERE slot=0 ORDER BY id")
		if e != nil {
			return nil, e
		}
		for _, row := range files {
			file := themeAsset{
				ID:   str(row, "id"),
				Kind: str(row, "kind"),
				Name: str(row, "name"),
				Data: row["data"].([]byte),
			}
			if file.Kind == "background" {
				if doc.Settings["background"] != true {
					continue
				}
			} else if !slices.ContainsFunc(fontOptions, func(k string) bool { return doc.Settings[k] == "asset:"+file.ID }) {
				continue
			}
			doc.Assets = append(doc.Assets, file)
		}
	} else {
		delete(doc.Settings, "background")
		for _, k := range fontOptions {
			if strings.HasPrefix(str(doc.Settings, k), "asset:") {
				doc.Settings[k] = "default"
			}
		}
	}
	if q.Get("code") == "true" {
		return M{"code": themeCode + base64.RawURLEncoding.EncodeToString([]byte(encode(doc)))}, nil
	}
	return doc, nil
}
func reviewTheme(current, m M) (*themeReview, error) {
	raw := strings.TrimSpace(str(m, "content"))
	if raw == "" || len(raw) > maxThemeSize {
		return nil, errTheme
	}
	data := []byte(raw)
	if code, ok := strings.CutPrefix(raw, themeCode); ok {
		if len(code) > 96<<10 {
			return nil, errTheme
		}
		var err error
		data, err = base64.RawURLEncoding.DecodeString(code)
		if err != nil {
			return nil, errTheme
		}
	}
	var doc themeDocument
	if !utf8.Valid(data) || json.Unmarshal(data, &doc) != nil || doc.Format != "bqtrain-theme" || doc.Version < 1 ||
		len(doc.Settings) > 160 ||
		len(doc.Settings) == 0 ||
		len(doc.Assets) > 4 {
		return nil, errTheme
	}
	original := obj(current["settings"])
	result := &themeReview{Name: transfer.Short(doc.Name, 80), Settings: M{}, Warnings: []string{}, Changes: []string{}}
	for k, v := range original {
		result.Settings[k] = v
	}
	if doc.Version > 1 {
		result.Warnings = append(result.Warnings, "主题版本较新，将只导入兼容设置")
	}
	available := map[string]bool{}
	var assets []M
	if list, ok := current["assets"].([]M); ok {
		assets = list
	}
	for _, asset := range assets {
		if asset["kind"] == "font" {
			available[str(asset, "id")] = true
		}
	}
	background := false
	if m["assets"] == true {
		for _, input := range doc.Assets {
			file, e := prepareStyleAsset(input.Kind, input.Name, input.Data)
			if e != nil || file.ID != input.ID || file.Kind == "background" && background {
				result.Warnings = append(result.Warnings, "已跳过无效资源 "+transfer.Short(input.Name, 80))
				continue
			}
			if file.Kind == "font" {
				if available[file.ID] {
					continue
				}
				if len(available) >= 3 {
					result.Warnings = append(result.Warnings, "已达到 3 个导入字体上限")
					continue
				}
				available[file.ID] = true
			} else {
				background = true
			}
			result.Changes = append(result.Changes, file.Kind+" · "+file.Name)
			result.files = append(result.files, file)
		}
	}
	for k, v := range doc.Settings {
		if m["layout"] != true && slices.Contains(layoutOptions, k) {
			continue
		}
		if !validStyleValue(k, v) {
			result.Warnings = append(result.Warnings, "跳过未知或无效设置 "+transfer.Short(k, 70))
			continue
		}
		if k == "background" && (m["assets"] != true || v == true && !background) {
			continue
		}
		if slices.Contains(fontOptions, k) {
			if id, ok := strings.CutPrefix(v.(string), "asset:"); ok && !available[id] {
				result.Warnings = append(result.Warnings, "缺少字体 "+k)
				continue
			}
		}
		if encode(original[k]) != encode(v) {
			result.Changes = append(result.Changes, k)
		}
		result.Settings[k] = v
	}
	slices.Sort(result.Changes)
	slices.Sort(result.Warnings)
	result.Stamp = transfer.ID(
		raw,
		str(current, "revision"),
		encode(m["assets"]),
		encode(m["layout"]),
		encode(result.Settings),
	)
	return result, nil
}
