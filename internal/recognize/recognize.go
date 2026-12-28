// Package recognize performs offline image and scanned-document recognition.
// Results are ordered text lines with origin at the top left, scaled to [0,1].
package recognize

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

type Box struct {
	Text       string  `json:"text"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	Width      float64 `json:"w"`
	Height     float64 `json:"h"`
	Confidence float64 `json:"confidence"`
}
type Page struct {
	Index int   `json:"index"`
	Lines []Box `json:"lines"`
}
type Result struct {
	Text   string `json:"text"`
	Pages  []Page `json:"pages"`
	Engine string `json:"engine"`
}
type Options struct {
	Language string
	PDF      bool
}

type Status struct {
	Engine    string   `json:"engine"`
	Languages []string `json:"languages"`
	PDF       bool     `json:"pdf"`
	Available bool     `json:"available"`
}

var unavailable = errors.New("未检测到可用的文字识别引擎。可安装 Tesseract 及对应语言包，PDF 另需 Poppler")
var limits = make(chan struct{}, 2)
var visionLanguages = sync.OnceValue(nativeLanguages)

func Inspect(ctx context.Context) Status {
	if langs := visionLanguages(); len(langs) > 0 && os.Getenv("BQTRAIN_OCR_ENGINE") != "tesseract" {
		return Status{"vision", slices.Clone(langs), true, true}
	}
	return inspectPortable(ctx)
}

func Read(ctx context.Context, data []byte, opt Options) (result Result, err error) {
	if len(data) == 0 || len(data) > 32<<20 {
		return result, errors.New("图片或文档为空或超过 32 MiB")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()
	select {
	case limits <- struct{}{}:
		defer func() { <-limits }()
	case <-ctx.Done():
		return result, ctx.Err()
	}
	info := Inspect(ctx)
	if !info.Available {
		return result, unavailable
	}
	if opt.Language == "auto" {
		opt.Language = ""
	}
	if opt.Language != "" && !slices.Contains(info.Languages, opt.Language) {
		return result, errors.New("所选 OCR 语言未安装")
	}
	vision := info.Engine == "vision"
	result.Engine = info.Engine
	total := 1
	if opt.PDF {
		if !info.PDF {
			return result, errors.New("扫描 PDF 需要 Poppler 的 pdftoppm 和 pdfinfo")
		}
		if vision {
			total = nativePageCount(data)
		} else {
			total = portablePageCount(ctx, data)
		}
		if total < 1 || total > 128 {
			return result, errors.New("请使用可读取的 PDF，每次识别 1 至 128 页")
		}
	}
	var combined strings.Builder
	lines := 0
	for index := 1; index <= total; index++ {
		if err = ctx.Err(); err != nil {
			return result, err
		}
		var boxes []Box
		page := 0
		if opt.PDF {
			page = index
		}
		if vision {
			boxes, err = nativeRead(ctx, data, page, opt.Language)
		} else {
			boxes, err = portableRead(ctx, data, page, opt.Language, info.Languages)
		}
		if err != nil {
			return result, fmt.Errorf("第 %d 页识别失败，%w", index, err)
		}
		out := Page{Index: index, Lines: []Box{}}
		for _, b := range boxes {
			b.Text = strings.TrimSpace(b.Text)
			if b.Text == "" || strings.ContainsRune(b.Text, 0) {
				continue
			}
			b.X, b.Y = math.Max(0, b.X), math.Max(0, b.Y)
			b.Width, b.Height = math.Min(1-b.X, b.Width), math.Min(1-b.Y, b.Height)
			if !(b.Width > 0 && b.Height > 0) {
				continue
			}
			lines++
			if combined.Len()+len(b.Text) > 8<<20 || lines > 100000 {
				return result, errors.New("识别结果过长，请分批读取")
			}
			out.Lines = append(out.Lines, b)
			combined.WriteString(b.Text)
			combined.WriteByte('\n')
		}
		result.Pages = append(result.Pages, out)
		combined.WriteByte('\n')
	}
	result.Text = strings.TrimSpace(combined.String())
	if result.Text == "" {
		return result, errors.New("没有识别到文字，请调整清晰度或指定识别语言")
	}
	return result, nil
}
