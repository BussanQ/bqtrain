package native

import (
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"math"
	"net/http"
	"slices"
	"strings"
)

type detailSettings struct {
	id, prompt                              string
	confidence, crop                        float64
	drop, dilation, feather, guide, maximum int
	fitCrop                                 bool
}

func (s *Service) detailConfig(model mediaModel, m M) (detailSettings, error) {
	var d detailSettings
	if s.member != nil {
		return d, noAccess
	}
	if model.exe != "sd-cli" &&
		!slices.Contains([]string{"sd15", "sdxl", "flux", "qwen-image", "sd3", "z-image", "chroma"}, model.family) {
		return d, errors.New("请为细节修复选择支持局部重绘的模型")
	}
	d.id = str(m, "model")
	if d.id == "" {
		d.id = "sam31"
	}
	found := false
	for _, a := range assistCatalog {
		if a.ID == d.id && a.Tool == "segment" && s.assistReady(a) != "" {
			found = true
		}
	}
	if !found {
		return d, errors.New("请先下载用于修复的选区模型")
	}
	d.prompt = strings.ReplaceAll(strings.ReplaceAll(str(m, "targets"), "，", ","), ",", "\n")
	if d.prompt == "" {
		d.prompt = "face"
	}
	if len(d.prompt) > 2048 || len(str(m, "prompt")) > 32<<10 || len(str(m, "negative_prompt")) > 32<<10 {
		return d, errors.New("细节修复提示词过长")
	}
	if _, e := maskPrompt(d.prompt); e != nil {
		return d, e
	}
	for k, b := range map[string][3]float64{"confidence": {.01, .99}, "crop_factor": {1, 10}, "guide_size": {64, 2048, 1}, "max_size": {64, 2048, 1}, "dilation": {-128, 128, 1}, "feather": {0, 100, 1}, "drop_size": {1, 1024, 1}, "steps": {1, 100, 1}, "guidance": {0, 50}, "denoise": {.01, 1}} {
		if e := visualRange(m, k, b[0], b[1], b[2] == 1); e != nil {
			return d, e
		}
	}
	d.confidence = mediaFloat(m, "confidence", .5)
	d.crop = mediaFloat(m, "crop_factor", 3)
	d.guide = int(mediaFloat(m, "guide_size", 512))
	d.maximum = int(mediaFloat(m, "max_size", 1024))
	d.drop = int(mediaFloat(m, "drop_size", 10))
	d.dilation = int(mediaFloat(m, "dilation", 10))
	d.feather = int(mediaFloat(m, "feather", 5))
	d.fitCrop = m["guide_size_for"] == "crop_region"
	return d, nil
}

func (d detailSettings) cropBounds(bounds, box image.Rectangle, multiple int) (image.Rectangle, int, int) {
	width, height := box.Dx(), box.Dy()
	margin := max(0, d.dilation) + d.feather*2
	x, y := max(margin, int(float64(width)*(d.crop-1)/2)), max(margin, int(float64(height)*(d.crop-1)/2))
	crop := box
	crop.Min = crop.Min.Sub(image.Pt(x, y))
	crop.Max = crop.Max.Add(image.Pt(x, y))
	crop = crop.Intersect(bounds)
	target := min(width, height)
	if d.fitCrop {
		target = min(crop.Dx(), crop.Dy())
	}
	factor := min(float64(d.guide)/float64(max(1, target)), float64(d.maximum)/float64(max(1, crop.Dx(), crop.Dy())))
	align := func(n int) int {
		return min(d.maximum/multiple*multiple, max(64, int(math.Round(float64(n)*factor/float64(multiple)))*multiple))
	}
	return crop, align(crop.Dx()), align(crop.Dy())
}

func (s *Service) improveImage(ctx context.Context, model mediaModel, m M, raw []byte, update func(M)) ([]byte, error) {
	options := obj(m["detailer"])
	d, e := s.detailConfig(model, options)
	if e != nil {
		return nil, e
	}
	req, e := http.NewRequestWithContext(ctx, "POST", "/api/inference/images/segment", nil)
	if e != nil {
		return nil, e
	}
	update(M{"phase": "segment"})
	response, e := s.mediaAssist(
		req,
		"segment",
		"",
		M{
			"id":        d.id,
			"threshold": d.confidence,
			"prompt":    d.prompt,
			"image":     base64.StdEncoding.EncodeToString(raw),
			"_detail":   d,
		},
	)
	if e != nil {
		return nil, e
	}
	regions := list(obj(response)["regions"])
	m["_detail_count"] = len(regions)
	if len(regions) == 0 {
		return raw, nil
	}
	mask, e := mediaRaster(str(obj(response), "mask"))
	if e != nil {
		return nil, e
	}
	source, e := decodeMediaImage(raw)
	if e != nil {
		return nil, e
	}
	if mask.Bounds() != source.Bounds() {
		return nil, errors.New("修复选区的尺寸不符")
	}
	combined := image.NewRGBA(source.Bounds())
	draw.Draw(combined, combined.Bounds(), source, image.Point{}, draw.Src)
	for i, row := range regions {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		r := list(row)
		if len(r) != 4 {
			return nil, badReply
		}
		rect := make([]int, 4)
		for n, v := range r {
			rect[n] = int(mediaFloat(M{"n": v}, "n", -1))
		}
		box := image.Rect(rect[0], rect[1], rect[2], rect[3])
		if box.Empty() || !box.In(source.Bounds()) {
			return nil, badReply
		}
		crop, w, h := d.cropBounds(source.Bounds(), box, max(8, renderFamily(model.family).multiple))
		bounds := image.Rect(0, 0, crop.Dx(), crop.Dy())
		matte := image.NewGray(bounds)
		draw.Draw(matte, bounds, mask, crop.Min, draw.Src)
		region := combined.SubImage(crop)
		input, e := layerPNG(resizeMedia(region, w, h))
		if e != nil {
			return nil, e
		}
		maskInput, e := layerPNG(resizeMedia(matte, w, h))
		if e != nil {
			return nil, e
		}
		pass := M{
			"width":      w,
			"height":     h,
			"init_image": input,
			"mask_image": maskInput,
			"strength":   mediaFloat(options, "denoise", .5),
			"seed":       num(m, "seed") + i + 1,
			"loras":      m["loras"],
		}
		for _, key := range []string{"prompt", "negative_prompt", "guidance", "steps", "sampler", "schedule_type"} {
			pass[key] = m[key]
			if v := options[key]; v != nil && v != "" {
				pass[key] = v
			}
		}
		result, e := s.localImage(ctx, model, pass, func(info M) {
			info["phase"], info["region"], info["regions"] = "detail", i+1, len(regions)
			update(info)
		})
		if e != nil {
			return nil, e
		}
		patch, e := decodeMediaImage(result)
		if e != nil {
			return nil, e
		}
		patch = resizeMedia(patch, crop.Dx(), crop.Dy())
		alpha := image.NewAlpha(bounds)
		for y := range bounds.Dy() {
			for x := range bounds.Dx() {
				alpha.SetAlpha(x, y, color.Alpha{A: matte.GrayAt(x, y).Y})
			}
		}
		draw.DrawMask(combined, crop, patch, image.Point{}, alpha, image.Point{}, draw.Over)
	}
	return encodeMediaPNG(combined)
}
