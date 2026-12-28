package native

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"image"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"

	"bqtrain/internal/transfer"
)

type themeAsset struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	Data []byte `json:"data"`
	mime string
}

func bundledFont(id string) []byte {
	switch id {
	case "go":
		return goregular.TTF
	case "gobold":
		return gobold.TTF
	case "gomono":
		return gomono.TTF
	}
	return nil
}
func fontType(data []byte) string {
	if len(data) < 48 || len(data) > 1536<<10 {
		return ""
	}
	// Browsers validate fonts again through FontFace.load(). Never open an
	// imported font as an OS font, register it system-wide, or use its path.
	format := string(data[:4])
	be := binary.BigEndian
	switch format {
	case "OTTO", "\x00\x01\x00\x00":
		if _, e := sfnt.Parse(data); e != nil {
			return ""
		}
		if format == "OTTO" {
			return "font/otf"
		}
		return "font/ttf"
	case "wOFF", "wOF2":
		n := int(be.Uint16(data[12:]))
		size := be.Uint32(data[16:])
		if int(be.Uint32(data[8:])) != len(data) || n < 1 || n > 256 || size < 12 || size > 16<<20 ||
			be.Uint16(data[14:]) != 0 {
			return ""
		}
		if format == "wOF2" {
			if length := be.Uint32(data[20:]); length == 0 || uint64(length)+48 > uint64(len(data)) {
				return ""
			}
			return "font/woff2"
		}
		if len(data) < 44+n*20 {
			return ""
		}
		for j := 0; j < n; j++ {
			table := data[44+20*j:]
			off, packed, raw := uint64(be.Uint32(table[4:])), uint64(be.Uint32(table[8:])), uint64(be.Uint32(table[12:]))
			if off < uint64(44+n*20) || off+packed > uint64(len(data)) || packed > raw || raw > uint64(size) {
				return ""
			}
		}
		return "font/woff"
	}
	return ""
}
func prepareStyleAsset(kind, name string, data []byte) (themeAsset, error) {
	asset := themeAsset{Kind: kind, Name: transfer.Short(filepath.Base(strings.ReplaceAll(name, `\`, "/")), 100)}
	if asset.Name == "." || asset.Name == "" || strings.ContainsAny(asset.Name, "\r\n") {
		asset.Name = kind
	}
	switch kind {
	case "font":
		if asset.mime = fontType(data); asset.mime == "" {
			return asset, errors.New("请使用 1.5 MiB 以内的 TTF、OTF、WOFF 或 WOFF2 字体")
		}
	case "background":
		cfg, format, e := image.DecodeConfig(bytes.NewReader(data))
		if len(data) > 10<<20 || e != nil || !slices.Contains([]string{"png", "jpeg", "webp", "gif"}, format) ||
			int64(cfg.Width)*int64(cfg.Height) > 24_000_000 {
			return asset, errors.New("请选择 10 MiB 以内的 PNG、JPEG、WebP 或 GIF 背景图片")
		}
		img, e := decodeMediaImage(data)
		if e != nil {
			return asset, e
		}
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		if d := max(w, h); d > 2560 {
			img = resizeMedia(img, max(1, w*2560/d), max(1, h*2560/d))
		}
		data, e = encodeMediaPNG(img)
		if e != nil || len(data) > 10<<20 {
			return asset, errors.New("处理后的背景过大，请使用较小的图片")
		}
		asset.mime = "image/png"
	default:
		return asset, errTheme
	}
	asset.Data = data
	asset.ID = transfer.Digest(data)[:32]
	return asset, nil
}
func storeThemeAsset(tx *sql.Tx, file themeAsset) error {
	if file.Kind == "background" {
		if _, e := tx.Exec("DELETE FROM bq_style_assets WHERE slot=0 AND kind='background'"); e != nil {
			return e
		}
	}
	_, e := tx.Exec(
		`INSERT OR IGNORE INTO bq_style_assets(slot,id,kind,name,media,data) VALUES(0,?,?,?,?,?)`,
		file.ID,
		file.Kind,
		file.Name,
		file.mime,
		file.Data,
	)
	return e
}
func checkStyleAssets(tx *sql.Tx, prefs M) error {
	files, e := rows(tx, "SELECT id,kind FROM bq_style_assets WHERE slot=0")
	if e != nil {
		return e
	}
	fonts := map[string]bool{}
	background := false
	for _, file := range files {
		if file["kind"] == "font" {
			fonts[str(file, "id")] = true
		} else {
			background = true
		}
	}
	if len(fonts) > 3 {
		return errors.New("每个账户最多导入三个字体，请先移除不用的字体")
	}
	for _, k := range fontOptions {
		if id, ok := strings.CutPrefix(str(prefs, k), "asset:"); ok && !fonts[id] {
			return errors.New("指定的字体已移除")
		}
	}
	if prefs["background"] == true && !background {
		return errors.New("请先上传背景图")
	}
	return nil
}
func deviceFonts(ctx context.Context) []string {
	home, e := os.UserHomeDir()
	if e != nil {
		return []string{}
	}
	var folders []string
	switch runtime.GOOS {
	case "darwin":
		folders = []string{"/Library/Fonts", "/System/Library/Fonts", filepath.Join(home, "Library/Fonts")}
	case "windows":
		folders = []string{
			filepath.Join(os.Getenv("WINDIR"), "Fonts"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft/Windows/Fonts"),
		}
	default:
		folders = []string{
			"/usr/share/fonts",
			"/usr/local/share/fonts",
			filepath.Join(home, ".local/share/fonts"),
			filepath.Join(home, ".fonts"),
		}
	}
	return scanFontFamilies(ctx, folders)
}
func scanFontFamilies(ctx context.Context, folders []string) []string {
	seen := map[string]bool{}
	names := []string{}
	budget := 4500
	for _, dir := range folders {
		if !filepath.IsAbs(dir) || ctx.Err() != nil || budget <= 0 {
			continue
		}
		root, e := os.OpenRoot(dir)
		if e != nil {
			continue
		}
		_ = fs.WalkDir(root.FS(), ".", func(path string, de fs.DirEntry, err error) error {
			if budget <= 0 || ctx.Err() != nil {
				return fs.SkipAll
			}
			if err != nil || de.Type()&os.ModeSymlink != 0 {
				return nil
			}
			if de.IsDir() {
				if strings.Count(path, "/") > 6 {
					return fs.SkipDir
				}
				return nil
			}
			if !de.Type().IsRegular() ||
				!slices.Contains([]string{".ttf", ".otf", ".ttc"}, strings.ToLower(filepath.Ext(path))) {
				return nil
			}
			budget--
			f, e := root.Open(filepath.FromSlash(path))
			if e != nil {
				return nil
			}
			defer f.Close()
			if st, e := f.Stat(); e != nil || !st.Mode().IsRegular() || st.Size() > 256<<20 {
				return nil
			}
			fonts, e := sfnt.ParseCollectionReaderAt(f)
			if e != nil {
				return nil
			}
			for n := 0; n < min(64, fonts.NumFonts()); n++ {
				face, e := fonts.Font(n)
				if e != nil {
					continue
				}
				name, e := face.Name(nil, sfnt.NameIDFamily)
				if e == nil && installedFontName.MatchString(name) && !seen[name] {
					seen[name] = true
					names = append(names, name)
				}
			}
			return nil
		})
		root.Close()
	}
	slices.Sort(names)
	return names
}
