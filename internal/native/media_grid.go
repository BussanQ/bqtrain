package native

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"

	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

type gridAxis struct {
	key    string
	values []any
	index  int
}

func parseGridAxis(model mediaModel, m, raw M) (gridAxis, error) {
	a := gridAxis{str(raw, "field"), list(raw["values"]), num(raw, "index")}
	if len(a.values) < 1 || len(a.values) > 64 {
		return a, errors.New("每个对照轴需要一到六十四个值")
	}
	if model.exe != "diffusers" &&
		!slices.Contains(
			[]string{
				"seed",
				"steps",
				"guidance",
				"sampler",
				"schedule_type",
				"strength",
				"clip_skip",
				"cfg_rescale",
				"lora_weight",
				"prompt_sr",
			},
			a.key,
		) {
		return a, errors.New("此引擎不支持所选的对照轴")
	}
	for _, v := range a.values {
		value, _ := v.(string)
		switch a.key {
		case "steps",
			"guidance",
			"clip_skip",
			"cfg_rescale",
			"seed",
			"shift",
			"base_shift",
			"max_shift",
			"strength",
			"variation_seed",
			"variation_strength",
			"lora_weight":
			ranges := map[string][3]float64{
				"steps":              {1, 100, 1},
				"guidance":           {0, 50},
				"seed":               {0, 4294967295, 1},
				"clip_skip":          {0, 24, 1},
				"cfg_rescale":        {0, 1},
				"strength":           {.01, 1},
				"variation_seed":     {0, 4294967295, 1},
				"variation_strength": {0, 1},
				"lora_weight":        {0, 2},
			}
			bounds, ok := ranges[a.key]
			if !ok {
				bounds = [3]float64{.0001, 100}
			}
			if err := visualRange(M{a.key: v}, a.key, bounds[0], bounds[1], bounds[2] == 1); err != nil || v == nil {
				return a, fmt.Errorf("请检查 %s 对照值", a.key)
			}
			if a.key == "lora_weight" && (a.index < 0 || a.index >= len(list(m["loras"]))) {
				return a, errors.New("所选 LoRA 不在当前列表中")
			}
			if a.key == "strength" && str(m, "init_image") == "" {
				return a, errors.New("重绘强度对照需要原图")
			}
		case "sampler":
			if !slices.Contains([]string{"euler", "euler_a", "dpmpp_2m", "dpmpp_2m_sde", "unipc_2m"}, value) {
				return a, errors.New("无效的对照采样器")
			}
		case "schedule_type":
			if !slices.Contains([]string{"uniform", "karras", "exponential"}, value) {
				return a, errors.New("无效的对照调度器")
			}
		case "prompt_sr":
			if value == "" || len(value) > 256 {
				return a, errors.New("提示词替换值不能为空，最多 256 字节")
			}
		default:
			return a, errors.New("不支持的对照参数")
		}
	}
	if a.key == "prompt_sr" && !strings.Contains(str(m, "prompt"), fmt.Sprint(a.values[0])) {
		return a, errors.New("提示词中找不到待替换的第一项")
	}
	return a, nil
}
func (a gridAxis) apply(m M, v any) {
	switch a.key {
	case "prompt_sr":
		m["prompt"] = strings.ReplaceAll(str(m, "prompt"), fmt.Sprint(a.values[0]), fmt.Sprint(v))
	case "lora_weight":
		loras := slices.Clone(list(m["loras"]))
		item := maps.Clone(obj(loras[a.index]))
		item["weight"] = v
		loras[a.index] = item
		m["loras"] = loras
	case "":
	default:
		m[a.key] = v
	}
}
func gridParameters(model mediaModel, m M) (gridAxis, gridAxis, error) {
	raw := obj(m["xy"])
	var x, y gridAxis
	if str(m, "provider_id") != "" || num(m, "batch_size") > 1 || m["prompts"] != nil || m["seeds"] != nil ||
		model.family == "qwen-layered" {
		return x, y, errors.New("参数对照需要本地模型和单张批次，不能与提示词列表、种子列表或分层合用")
	}
	x, e := parseGridAxis(model, m, obj(raw["x"]))
	if e != nil {
		return x, y, e
	}
	if raw["y"] != nil {
		y, e = parseGridAxis(model, m, obj(raw["y"]))
		if e != nil {
			return x, y, e
		}
		if x.key == y.key && (x.key != "lora_weight" || x.index == y.index) {
			return x, y, errors.New("请选择不同的对照轴")
		}
	} else {
		y.values = []any{nil}
	}
	if len(x.values)*len(y.values) > 64 {
		return x, y, errors.New("每次最多对照 64 个组合")
	}
	return x, y, nil
}

func gridCaption(canvas *image.RGBA, x, y, width int, text string) {
	var ascii strings.Builder
	for _, r := range text {
		if r > 126 || r < 32 {
			r = '?'
		}
		ascii.WriteRune(r)
	}
	label := ascii.String()
	if strings.Contains(label, "?") {
		label = strings.SplitN(label, "=", 2)[0]
	}
	if len(label) > width/7 {
		label = label[:max(0, width/7-1)]
	}
	d := font.Drawer{
		Dst:  canvas,
		Src:  image.NewUniform(color.RGBA{228, 232, 233, 255}),
		Face: basicfont.Face7x13,
		Dot:  fixed.P(x, y),
	}
	d.DrawString(label)
}

func (s *Service) renderGrid(ctx context.Context, model mediaModel, m M, update func(M)) ([]M, error) {
	x, y, e := gridParameters(model, m)
	if e != nil {
		return nil, e
	}
	cols, rows := len(x.values), len(y.values)
	count := cols * rows
	side := min(512, 6016/max(cols, rows))
	entries := make([]M, 0, count)
	ok := false
	defer func() {
		if !ok {
			for _, item := range entries {
				_ = s.deleteMedia("image", str(item, "id"))
			}
		}
	}()
	base := maps.Clone(m)
	delete(base, "xy")
	if mediaFloat(base, "seed", -1) < 0 {
		base["seed"] = rand.IntN(2147483647)
	}
	var grid *image.RGBA
	cellW, cellH := 0, 0
	for j, b := range y.values {
		for i, a := range x.values {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			request := maps.Clone(base)
			x.apply(request, a)
			y.apply(request, b)
			index := j*cols + i
			request["_cell"] = M{"x": a, "y": b, "index": index, "x_field": x.key, "y_field": y.key}
			if e := validateVisual("image", request); e != nil {
				return nil, e
			}
			row, e := s.renderImages(ctx, model, request, func(p M) {
				p["fraction"] = (float64(index) + mediaFloat(p, "fraction", 0)) / float64(count)
				p["grid_index"], p["grid_total"] = index+1, count
				update(p)
			})
			if e != nil {
				return nil, e
			}
			entries = append(entries, row...)
			if endRequested(ctx) && index+1 < count {
				ok = true
				return entries, nil
			}
			if len(row) != 1 {
				return nil, errors.New("对照生成未返回单张图片")
			}
			file, _, e := s.openMedia("image", str(row[0], "id"))
			if e != nil {
				return nil, e
			}
			thumb, e := mediaThumb(file, side)
			file.Close()
			if e != nil {
				return nil, e
			}
			pic, e := decodeMediaImage(thumb)
			if e != nil {
				return nil, e
			}
			if grid == nil {
				cellW, cellH = max(84, pic.Bounds().Dx())+4, pic.Bounds().Dy()+36
				grid = image.NewRGBA(image.Rect(0, 0, cellW*cols, cellH*rows))
				draw.Draw(grid, grid.Bounds(), image.NewUniform(color.RGBA{25, 31, 37, 255}), image.Point{}, draw.Src)
			}
			offset := image.Pt(i*cellW, j*cellH)
			draw.Draw(grid, pic.Bounds().Add(offset), pic, pic.Bounds().Min, draw.Src)
			gridCaption(grid, offset.X+3, offset.Y+cellH-21, cellW, fmt.Sprintf("%d %s=%v", index+1, x.key, a))
			if y.key != "" {
				gridCaption(grid, offset.X+3, offset.Y+cellH-6, cellW, fmt.Sprintf("%s=%v", y.key, b))
			}
		}
	}
	imageData, e := encodeMediaPNG(grid)
	if e != nil {
		return nil, e
	}
	meta := mediaVisualMeta(model, base)
	meta["width"], meta["height"], meta["workflow"], meta["xy"] = grid.Bounds().Dx(), grid.Bounds().Dy(), "xy", m["xy"]
	record, e := s.saveMedia(ctx, "image", meta, bytes.NewReader(imageData))
	if e != nil {
		return nil, e
	}
	ok = true
	return append([]M{record}, entries...), nil
}
