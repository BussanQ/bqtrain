package native

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"path/filepath"

	xdraw "golang.org/x/image/draw"
)

func mediaRaster(src string) (image.Image, error) {
	raw, err := mediaBase64(src, mediaPictureMax)
	if err != nil {
		return nil, err
	}
	return decodeMediaImage(raw)
}
func layerPNG(img image.Image) (string, error) {
	b, e := encodeMediaPNG(img)
	if e != nil {
		return "", e
	}
	if len(b) > mediaPictureMax {
		return "", errMediaSize
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

var lanczos3 = &xdraw.Kernel{Support: 3, At: func(t float64) float64 {
	if t == 0 {
		return 1
	}
	if t >= 3 {
		return 0
	}
	u := t * math.Pi
	return 3 * math.Sin(u) * math.Sin(u/3) / (u * u)
}}

func (s *Service) upscalePixels(
	ctx context.Context,
	src image.Image,
	w, h int,
	model string,
	update func(M),
) ([]byte, error) {
	if w < 8 || h < 8 || max(w, h) > 8192 || w*h > 40_000_000 {
		return nil, errors.New("放大后图像过大，请缩小倍数")
	}
	if model == "" || model == "lanczos" {
		out := image.NewNRGBA(image.Rect(0, 0, w, h))
		lanczos3.Scale(out, out.Bounds(), src, src.Bounds(), xdraw.Src, nil)
		return encodeMediaPNG(out)
	}
	if s.member != nil || !s.owner() {
		return nil, noAccess
	}
	var p string
	for _, a := range assistCatalog {
		if a.Tool == "upscale" && a.ID == model {
			p = s.assistReady(a)
			break
		}
	}
	if p == "" {
		return nil, errors.New("请先下载所选放大模型")
	}
	dir, e := os.MkdirTemp(s.root, ".upscale-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(dir)
	raw, e := encodeMediaPNG(src)
	if e != nil {
		return nil, e
	}
	input, e := mediaTemp(dir, "source.png", bytes.NewReader(raw), mediaPictureMax)
	if e != nil {
		return nil, e
	}
	dst := join(dir, "result.png")
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	release, e := s.compute.reserve(ctx, "upscale", false, true, cancel)
	if e != nil {
		return nil, e
	}
	defer release()
	cfg := M{"input": input, "output": dst, "folder": filepath.Dir(p), "width": w, "height": h}
	result, e := s.runWorker(ctx, "upscale", cfg, nil, func(info M) error {
		if update != nil {
			update(info)
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	if num(result, "width") != w || num(result, "height") != h {
		return nil, errors.New("放大输出尺寸无效")
	}
	output, e := readMediaOutput(dst, mediaPictureMax)
	if e != nil {
		return nil, e
	}
	// The neural model processes RGB. Preserve the supplied transparency.
	if opaque, ok := src.(interface{ Opaque() bool }); ok && !opaque.Opaque() {
		enlarged, e := decodeMediaImage(output)
		if e != nil {
			return nil, e
		}
		alpha := image.NewAlpha(image.Rect(0, 0, w, h))
		lanczos3.Scale(alpha, alpha.Bounds(), src, src.Bounds(), xdraw.Src, nil)
		out := image.NewRGBA(alpha.Bounds())
		draw.DrawMask(out, out.Bounds(), enlarged, image.Point{}, alpha, image.Point{}, draw.Src)
		return encodeMediaPNG(out)
	}
	return output, nil
}
func (s *Service) upscaleOnly(ctx context.Context, m M) (M, error) {
	if e := visualRange(m, "scale", 1, 4, false); e != nil {
		return nil, e
	}
	src, e := mediaRaster(str(m, "image"))
	if e != nil {
		return nil, e
	}
	scale := mediaFloat(m, "scale", 2)
	w, h := int(math.Round(float64(src.Bounds().Dx())*scale)), int(math.Round(float64(src.Bounds().Dy())*scale))
	b, e := s.upscalePixels(ctx, src, w, h, str(m, "id"), nil)
	if e != nil {
		return nil, e
	}
	metadata := M{
		"model":    m["id"],
		"prompt":   "原图放大",
		"width":    w,
		"height":   h,
		"workflow": "upscale",
		"steps":    nil,
		"guidance": nil,
		"seed":     nil,
		"upscale":  scale,
	}
	return s.saveMedia(ctx, "image", metadata, bytes.NewReader(b))
}

func (s *Service) prepareSource(ctx context.Context, model mediaModel, m M, progress func(M)) error {
	layer := obj(m["localized_edit"])
	if len(layer) == 0 && m["upscale"] == nil {
		return nil
	}
	if str(m, "init_image") == "" || str(m, "mask_image") != "" {
		return errors.New("放大或定位编辑需要一张未附加重绘蒙版的原图")
	}
	src, e := mediaRaster(str(m, "init_image"))
	if e != nil {
		return e
	}
	if m["upscale"] != nil {
		if len(layer) > 0 || str(m, "workflow") != "" && m["workflow"] != "upscale" || m["hires"] != nil {
			return errors.New("原图放大不能与其他工作流同时启用")
		}
		if e := visualRange(m, "upscale", 1, 4, false); e != nil {
			return e
		}
		k := mediaFloat(m, "upscale", 2)
		mult := max(8, renderFamily(model.family).multiple)
		w, h := int(
			math.Round(float64(src.Bounds().Dx())*k/float64(mult)),
		)*mult, int(
			math.Round(float64(src.Bounds().Dy())*k/float64(mult)),
		)*mult
		m["width"], m["height"] = w, h
		if e = validateVisual("image", m); e != nil {
			return e
		}
		up, e := s.upscalePixels(ctx, src, w, h, str(m, "upscale_model"), progress)
		if e != nil {
			return e
		}
		m["init_image"] = base64.StdEncoding.EncodeToString(up)
		if m["strength"] == nil {
			m["strength"] = .25
		}
		delete(m, "workflow")
		delete(m, "upscale")
		return nil
	}
	if m["workflow"] != "edit" {
		return errors.New("请在编辑工作流中使用定位图层")
	}
	overlay, e := mediaRaster(str(layer, "image"))
	if e != nil {
		return e
	}
	if src.Bounds() != overlay.Bounds() {
		return errors.New("定位图层必须与原图尺寸相同")
	}
	out := image.NewRGBA(src.Bounds())
	draw.Draw(out, out.Bounds(), src, image.Point{}, draw.Src)
	switch str(layer, "mode") {
	case "annotate":
		draw.Draw(out, out.Bounds(), overlay, image.Point{}, draw.Over)
	case "paint":
		mask := image.NewAlpha(src.Bounds())
		for y := range mask.Rect.Dy() {
			for x := range mask.Rect.Dx() {
				mask.SetAlpha(x, y, color.Alpha{A: color.GrayModel.Convert(overlay.At(x, y)).(color.Gray).Y})
			}
		}
		draw.DrawMask(out, out.Bounds(), image.White, image.Point{}, mask, image.Point{}, draw.Over)
	case "mask":
		refs := list(m["reference_images"])
		if len(refs) >= 16 {
			return errors.New("参考图过多，请留出一张蒙版的位置")
		}
		m["reference_images"] = append([]any{layer["image"]}, refs...)
		return nil
	default:
		return errors.New("无效的定位编辑模式")
	}
	m["init_image"], e = layerPNG(out)
	return e
}
