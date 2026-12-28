package native

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"
)

var invalidVisualPreset = errors.New("请检查生成预设。仅支持提示词和生成参数，不能保存令牌、路径、模型或素材")

// A portable preset is inert. No inherited connection, model, tool or
// filesystem capability can enter the queue through an imported preset.
func visualSettings(kind string, raw M) (M, error) {
	if len(raw) == 0 || len(raw) > 40 || len(encode(raw)) > 80<<10 {
		return nil, invalidVisualPreset
	}
	out := M{}
	for key, v := range raw {
		if v == nil || v == "" {
			continue
		}
		switch key {
		case "prompt", "negative":
			if _, ok := v.(string); !ok || len(str(raw, key)) > 32768 {
				return nil, invalidVisualPreset
			}
		case "preview", "hires", "sound", "localFill":
			if _, ok := v.(bool); !ok {
				return nil, invalidVisualPreset
			}
		case "sampler", "schedule", "keep", "refSize", "workflow":
			options := map[string][]string{
				"sampler": {"default", "euler", "euler_a", "dpmpp_2m", "dpmpp_2m_sde", "unipc_2m"},
				"schedule": {
					"uniform",
					"karras",
					"exponential",
				}, "keep": {"first", "last"}, "refSize": {"match", "max"}, "workflow": {"reference", "edit", "outpaint", "upscale"},
			}
			if !slices.Contains(options[key], str(raw, key)) {
				return nil, invalidVisualPreset
			}
		default:
			bounds := map[string][3]float64{
				"width":     {16, 6272, 1},
				"height":    {16, 6272, 1},
				"frames":    {1, 1024, 1},
				"fps":       {1, 120, 1},
				"steps":     {1, 100, 1},
				"guidance":  {0, 50},
				"guidance2": {0, 20},
				"flow":      {.001, 100},
				"audioFlow": {.001, 100},
				"seed":      {-1, 9007199254740991, 1},
				"batch":     {1, 32, 1},
				"scale":     {1, 4},
				"strength":  {.01, 1},
				"denoise":   {0, 1},
				"maskBlur":  {0, 128, 1},
				"padding":   {0, 1024, 1},
				"layers":    {1, 12, 1},
			}
			rangeOf, ok := bounds[key]
			if !ok || visualRange(raw, key, rangeOf[0], rangeOf[1], rangeOf[2] == 1) != nil {
				return nil, invalidVisualPreset
			}
		}
		out[key] = v
	}
	if len(out) == 0 || ((out["width"] == nil) != (out["height"] == nil)) ||
		kind == "video" && (num(out, "width") > 2048 || num(out, "height") > 2048) {
		return nil, invalidVisualPreset
	}
	return out, nil
}
func (s *Service) visualPresets(r *http.Request, kind string, m M) (M, error) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	key := "media_presets_" + kind
	items := list(s.get(key, []any{}))
	if r.Method == "GET" {
		return M{"items": items}, nil
	}
	if r.Method != "POST" {
		return nil, errMediaRoute
	}
	id := str(m, "id")
	i := slices.IndexFunc(items, func(v any) bool { return obj(v)["id"] == id })
	if id != "" && (i < 0 || m["version"] != obj(items[i])["version"]) {
		return nil, errors.New("预设已变更，请刷新")
	}
	if m["remove"] == true {
		if i < 0 {
			return nil, invalidVisualPreset
		}
		items = slices.Delete(items, i, i+1)
	} else {
		name := strings.TrimSpace(str(m, "name"))
		if name == "" || utf8.RuneCountInString(name) > 60 {
			return nil, errors.New("请输入 1 到 60 字的预设名")
		}
		for j, v := range items {
			if i != j && strings.EqualFold(str(obj(v), "name"), name) {
				return nil, errors.New("预设名已存在")
			}
		}
		settings, err := visualSettings(kind, obj(m["settings"]))
		if err != nil {
			return nil, err
		}
		if id == "" {
			if len(items) >= 128 {
				return nil, errors.New("生成预设已满，请先移除不再使用的预设")
			}
			id = randomID()
		}
		item := M{"id": id, "version": randomID(), "name": name, "settings": settings, "updated": now()}
		if i < 0 {
			items = append(items, item)
		} else {
			items[i] = item
		}
	}
	return M{"items": items, "id": id}, s.set(key, items)
}
