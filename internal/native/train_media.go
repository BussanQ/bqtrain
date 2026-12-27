package native

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

func (s *Service) mediaPresets(r *http.Request, m M) (M, error) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	const key = "bq_training_presets"
	settings := obj(s.get(key, M{"activePreset": "Default", "currentParams": M{}, "customPresets": []any{}, "saved": false}))
	if r.Method == "GET" {
		return settings, nil
	}
	m = safeTrainingConfig(m)
	if strings.HasSuffix(r.URL.Path, "/custom") {
		name := strings.TrimSpace(str(m, "name"))
		if r.Method == "DELETE" {
			name = r.URL.Query().Get("name")
		} else if r.Method != "PUT" {
			return nil, pass
		}
		if name == "" || name == "Default" {
			return nil, errors.New("无效预设名称")
		}
		presets := slices.DeleteFunc(list(settings["customPresets"]), func(a any) bool { return obj(a)["name"] == name })
		if r.Method == "PUT" {
			presets = append(presets, M{"name": name, "params": obj(m["params"])})
		}
		settings["customPresets"] = presets
	} else if r.Method == "PUT" {
		settings["activePreset"] = m["activePreset"]
		settings["currentParams"] = obj(m["currentParams"])
		settings["saved"] = true
	} else {
		return nil, pass
	}
	return settings, s.set(key, settings)
}

type mediaFamily struct {
	name, label, repo string
	resolution        int
}

var mediaFamilies = []mediaFamily{
	{"sdxl", "SDXL", "stabilityai/stable-diffusion-xl-base-1.0", 1024},
	{"sd15", "SD 1.5", "stable-diffusion-v1-5/stable-diffusion-v1-5", 512},
	{"sd3", "Stable Diffusion 3.5", "stabilityai/stable-diffusion-3.5-medium", 1024},
	{"flux", "FLUX.1", "black-forest-labs/FLUX.1-dev", 1024},
	{"wan", "Wan 2.1", "Wan-AI/Wan2.1-T2V-1.3B-Diffusers", 480},
}

func diffusionFamily(f mediaFamily) M {
	video := f.name == "wan"
	label := "DiT"
	if f.name == "sd15" || f.name == "sdxl" {
		label = "UNet"
	}
	defaults := M{
		"resolution":       f.resolution,
		"train_batch_size": 1,
		"mixed_precision":  "no",
		"base_precision":   "bf16",
		"cache_latents":    false,
	}
	item := M{
		"name":                  f.name,
		"label":                 f.label,
		"base_repos":            []string{f.repo},
		"default_base":          f.repo,
		"precision_modes":       []string{},
		"recommended_precision": "bf16",
		"supports_bucketing":    true,
		"supports_checkpoints":  true,
		"supports_samples":      !video,
		"is_video":              video,
		"params":                label,
		"defaults":              defaults,
		"gated":                 f.name == "flux" || f.name == "sd3",
		"vram_note":             "使用 Diffusers 训练 " + label + " LoRA。建议为完整基座准备足够的显存或内存。",
	}
	if video {
		item["note"] = "支持单个 Transformer 的 Wan 2.1 文生视频模型。使用每段素材开头的指定帧数，所有帧采用相同的变换。"
	}
	return item
}
func trainingClip(name string) bool {
	if !workspaceBaseName(name) || strings.HasPrefix(name, ".") {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".m4v", ".mov", ".avi", ".mkv", ".webm":
		return true
	}
	return false
}
func validClip(file io.Reader, name string) bool {
	var signature [12]byte
	if _, e := io.ReadFull(file, signature[:]); e != nil {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".mov", ".m4v":
		return string(signature[4:8]) == "ftyp"
	case ".webm", ".mkv":
		return string(signature[:4]) == "\x1a\x45\xdf\xa3"
	case ".avi":
		return string(signature[:4]) == "RIFF" && string(signature[8:]) == "AVI "
	}
	return false
}
func trainingMetadata(dir *os.Root, column string) map[string]string {
	captions := map[string]string{}
	f, e := openWorkspaceFile(dir, "metadata.jsonl")
	if e != nil {
		return captions
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, 16<<20))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var line M
		if json.Unmarshal(sc.Bytes(), &line) != nil {
			continue
		}
		name := str(line, "file_name")
		if name == "" {
			name = str(line, "filename")
		}
		if value, ok := line[column].(string); ok && len(value) <= 65536 {
			captions[name] = value
		}
	}
	return captions
}

func trainingImage(name string) bool {
	if !workspaceBaseName(name) || strings.HasPrefix(name, ".") {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".bmp":
		return true
	}
	return false
}
func captionName(name string) string { return strings.TrimSuffix(name, filepath.Ext(name)) + ".txt" }
func trainingPictures(dir *os.Root, column string) (M, []M, error) {
	entries, e := fs.ReadDir(dir.FS(), ".")
	if e != nil {
		return nil, nil, e
	}
	images := []M{}
	if column == "" {
		column = "text"
	}
	metadata := trainingMetadata(dir, column)
	captions, clips := 0, 0
	for _, file := range entries {
		name := file.Name()
		clip := trainingClip(name)
		if !trainingImage(name) && !clip {
			continue
		}
		f, e := openWorkspaceFile(dir, name)
		if e != nil {
			continue
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			continue
		}
		item := M{"filename": name, "kind": "image", "size_bytes": info.Size(), "caption_source": "none"}
		if clip {
			valid := validClip(f, name)
			f.Close()
			if !valid {
				continue
			}
			item["kind"] = "clip"
			clips++
		} else {
			cfg, _, e := image.DecodeConfig(io.LimitReader(f, 4<<20))
			f.Close()
			if e != nil {
				continue
			}
			item["width"], item["height"] = cfg.Width, cfg.Height
		}
		if caption := metadata[name]; caption != "" {
			item["caption"], item["caption_source"] = caption, "metadata"
		}
		for _, file := range []string{captionName(name), strings.TrimSuffix(name, filepath.Ext(name)) + ".caption"} {
			if side, e := openWorkspaceFile(dir, file); e == nil {
				data, _ := io.ReadAll(io.LimitReader(side, 65536))
				side.Close()
				item["caption"], item["caption_source"] = string(data), "sidecar"
				break
			}
		}
		if str(item, "caption") != "" {
			captions++
		}
		images = append(images, item)
	}
	return M{
		"name":          filepath.Base(dir.Name()),
		"path":          dir.Name(),
		"image_count":   len(images) - clips,
		"clip_count":    clips,
		"caption_count": captions,
	}, images, nil
}
func (s *Service) diffusionHTTP(w http.ResponseWriter, r *http.Request, route string, m M) (any, error) {
	root, e := s.datasetDir("diffusion", true)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	if r.Method == "GET" && route == "info" {
		entries, e := fs.ReadDir(root.FS(), ".")
		if e != nil {
			return nil, e
		}
		datasets := []M{}
		names := []string{}
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			dir, e := openWorkspaceDir(root, entry.Name())
			if e != nil {
				continue
			}
			meta, _, e := trainingPictures(dir, "text")
			dir.Close()
			if e == nil {
				datasets = append(datasets, meta)
				names = append(names, entry.Name())
			}
		}
		families := []M{}
		for _, family := range mediaFamilies {
			families = append(families, diffusionFamily(family))
		}
		return M{
			"families":                   families,
			"datasets":                   datasets,
			"dataset_names":              names,
			"continuation_dataset_names": []string{},
			"datasets_root":              root.Name(),
			"outputs_root":               s.workspaceLocation("fineTunes"),
		}, nil
	}
	if route == "dataset-examples" && r.Method == "GET" {
		return M{
			"examples": []M{
				{
					"id":          "shapes",
					"label":       "彩色几何图形",
					"repo":        "BQTrain",
					"license":     "本机合成",
					"image_cap":   12,
					"description": "用 12 张几何图形和同名描述文件检查图片训练与标注，无需联网。",
				},
			},
		}, nil
	}
	if route == "dataset/import-example" && r.Method == "POST" {
		return trainingExample(root, m)
	}
	if route == "dataset" && r.Method == "POST" {
		return uploadTrainingImages(w, r, root)
	}
	parts := strings.Split(route, "/")
	if len(parts) < 3 || parts[0] != "dataset" || !workspaceBaseName(parts[1]) {
		return nil, pass
	}
	dir, e := openWorkspaceDir(root, parts[1])
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	if r.Method == "GET" && parts[2] == "images" {
		_, items, e := trainingPictures(dir, r.URL.Query().Get("caption_column"))
		return M{"images": items}, e
	}
	if len(parts) != 4 || !trainingImage(parts[3]) && !trainingClip(parts[3]) {
		return nil, pass
	}
	name := parts[3]
	f, e := openWorkspaceFile(dir, name)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	switch r.Method + " " + parts[2] {
	case "GET image":
		st, e := f.Stat()
		if e != nil {
			return nil, e
		}
		http.ServeContent(w, r, name, st.ModTime(), f)
		return nil, sent
	case "DELETE image":
		if e := dir.Remove(name); e != nil {
			return nil, e
		}
		_ = dir.Remove(captionName(name))
		_ = dir.Remove(strings.TrimSuffix(name, filepath.Ext(name)) + ".caption")
		return M{"deleted": true}, nil
	case "PUT caption":
		text := str(m, "caption")
		if len(text) > 65536 {
			return nil, errors.New("说明过长")
		}
		temp := "." + randomID()
		if e = dir.WriteFile(temp, []byte(text), 0600); e != nil {
			return nil, e
		}
		defer dir.Remove(temp)
		e = dir.Rename(temp, captionName(name))
		return M{"filename": name, "caption": text, "caption_source": "sidecar"}, e
	}
	return nil, pass
}
func uploadTrainingImages(w http.ResponseWriter, r *http.Request, root *os.Root) (M, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<30)
	if e := r.ParseMultipartForm(8 << 20); e != nil {
		return nil, e
	}
	defer r.MultipartForm.RemoveAll()
	name := strings.TrimSpace(r.FormValue("name"))
	if !workspaceBaseName(name) || strings.HasPrefix(name, ".") || len(r.MultipartForm.File["files"]) == 0 {
		return nil, errors.New("请选择素材文件与有效目录名")
	}
	e := root.Mkdir(name, 0700)
	created := e == nil
	if !created && (!os.IsExist(e) || r.FormValue("create_only") == "true") {
		return nil, e
	}
	dir, e := openWorkspaceDir(root, name)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	added := []string{}
	done := false
	defer func() {
		if !done {
			for _, file := range added {
				dir.Remove(file)
			}
			if created {
				root.Remove(name)
			}
		}
	}()
	for _, part := range r.MultipartForm.File["files"] {
		file := part.Filename
		cap := int64(64 << 20)
		switch {
		case trainingImage(file):
		case trainingClip(file):
			cap = 512 << 20
		case file == "metadata.jsonl":
			cap = 16 << 20
		case workspaceBaseName(file) && !strings.HasPrefix(file, ".") && (filepath.Ext(file) == ".txt" || filepath.Ext(file) == ".caption"):
			cap = 65536
		default:
			return nil, errors.New("请上传图片、视频、同名 TXT / CAPTION 或 metadata.jsonl")
		}
		if part.Size > cap {
			return nil, errors.New("单个文件过大")
		}
		in, e := part.Open()
		if e != nil {
			return nil, e
		}
		if trainingImage(file) {
			_, _, e = image.DecodeConfig(io.LimitReader(in, 4<<20))
			if e != nil {
				in.Close()
				return nil, errors.New("图片格式无效")
			}
			if _, e = in.Seek(0, 0); e != nil {
				in.Close()
				return nil, e
			}
		}
		if trainingClip(file) {
			if !validClip(in, file) {
				in.Close()
				return nil, errors.New("视频格式无效")
			}
			if _, e = in.Seek(0, 0); e != nil {
				in.Close()
				return nil, e
			}
		}
		dest, e := dir.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			in.Close()
			return nil, e
		}
		added = append(added, file)
		_, e = io.Copy(dest, in)
		in.Close()
		err := dest.Close()
		if e != nil || err != nil {
			return nil, errors.Join(e, err)
		}
	}
	meta, _, e := trainingPictures(dir, "text")
	done = e == nil
	return meta, e
}
func (s *Service) validateDiffusion(m M) error {
	family := str(m, "model_family")
	if family == "" {
		base := str(m, "base_model")
		identify := strings.ToLower(filepath.Base(base))
		if filepath.IsAbs(base) {
			identify += " " + strings.ToLower(str(configAt(join(base, "model_index.json")), "_class_name"))
		}
		switch {
		case strings.Contains(identify, "sdxl"),
			strings.Contains(identify, "diffusionxl"),
			strings.Contains(identify, "diffusion-xl"):
			family = "sdxl"
		case strings.Contains(identify, "sd15"),
			strings.Contains(identify, "diffusion-v1"),
			strings.Contains(identify, "stablediffusionpipeline"):
			family = "sd15"
		case strings.Contains(identify, "sd3"), strings.Contains(identify, "diffusion-3"), strings.Contains(identify, "diffusion3"):
			family = "sd3"
		case strings.Contains(identify, "flux"):
			family = "flux"
		case strings.Contains(identify, "wan"):
			family = "wan"
		}
		m["model_family"] = family
	}
	if !slices.ContainsFunc(mediaFamilies, func(v mediaFamily) bool { return v.name == family }) {
		return errors.New("请选择支持的扩散模型系列")
	}
	scale := 16
	if family == "sdxl" || family == "sd15" {
		scale = 8
	}
	if n := num(m, "resolution"); n < 64 || n > 2048 || n%scale != 0 {
		return errors.New("无效训练分辨率，请检查模型系列要求")
	}
	if num(m, "num_gpus") > 1 {
		return errors.New("当前扩散训练仅支持单个设备")
	}
	if family == "wan" {
		if m["num_frames"] == nil {
			m["num_frames"] = 17
		}
		n := num(m, "num_frames")
		if n < 5 || n > 129 || (n-1)%4 != 0 || m["num_frames"] != float64(n) && m["num_frames"] != n {
			return errors.New("视频训练需要 5 至 129 帧，帧数应为 4 的倍数加 1")
		}
		if num(m, "sample_every") > 0 {
			return errors.New("视频训练不支持过程样图")
		}
	}
	name := str(m, "data_dir")
	if !filepath.IsAbs(name) {
		if !workspaceBaseName(name) {
			return errors.New("无效素材目录")
		}
		dir, e := s.datasetDir(join("diffusion", name), false)
		if e != nil {
			return e
		}
		m["data_dir"] = dir.Name()
		dir.Close()
	}
	path := str(m, "data_dir")
	if info, e := os.Lstat(path); e != nil || !info.IsDir() || filepath.Dir(path) == path {
		return errors.New("训练素材目录不可用")
	}
	return nil
}

func (s *Service) trainingSample(w http.ResponseWriter, r *http.Request, id string) (any, error) {
	if r.Method != "GET" || !jobKey.MatchString(id) {
		return nil, pass
	}
	row, e := one(s.db, "SELECT record AS run_json FROM bq_train_runs WHERE id=? AND media=1", id)
	if e != nil {
		return nil, e
	}
	run := obj(row["run"])
	file := r.URL.Query().Get("path")
	if !trainingImage(file) || !slices.ContainsFunc(list(run["samples"]), func(x any) bool { return obj(x)["path"] == file }) {
		return nil, pass
	}
	dir, e := s.libraryDefaultDir("fineTunes", false)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	out := str(run, "output_dir")
	if filepath.Dir(out) != dir.Name() {
		return nil, noAccess
	}
	f, e := openWorkspaceFile(dir, join(filepath.Base(out), file))
	if e != nil {
		return nil, e
	}
	defer f.Close()
	http.ServeContent(w, r, file, time.Time{}, f)
	return nil, sent
}

// An offline, deterministic starter dataset. No remote models or private
// photos are needed to try editing the captions and training a short run.
func trainingExample(root *os.Root, m M) (M, error) {
	if str(m, "id") != "shapes" {
		return nil, errors.New("未知示例集")
	}
	name := strings.TrimSpace(str(m, "name"))
	if name == "" {
		name = "shapes-" + randomID()[:8]
	}
	if !workspaceBaseName(name) || strings.HasPrefix(name, ".") {
		return nil, errors.New("无效的示例目录名")
	}
	if e := root.Mkdir(name, 0700); e != nil {
		return nil, e
	}
	complete := false
	defer func() {
		if !complete {
			_ = root.RemoveAll(name)
		}
	}()
	dir, e := openWorkspaceDir(root, name)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	palette := []struct {
		label string
		c     color.RGBA
	}{
		{"blue", color.RGBA{36, 94, 193, 255}}, {"green", color.RGBA{31, 155, 123, 255}},
		{"red", color.RGBA{205, 60, 80, 255}}, {"orange", color.RGBA{247, 141, 46, 255}},
	}
	for i, tint := range palette {
		for j, shape := range []string{"circle", "square", "diamond"} {
			imageData := image.NewRGBA(image.Rect(0, 0, 256, 256))
			cx, cy := 128+(i-2)*7, 128+(j-1)*8
			for y := 0; y < 256; y++ {
				for x := 0; x < 256; x++ {
					dx, dy := x-cx, y-cy
					a, b := max(dx, -dx), max(dy, -dy)
					pixel := color.RGBA{248, 247, 243, 255}
					if j == 0 && dx*dx+dy*dy < 78*78 || j == 1 && max(a, b) < 70 || j == 2 && a+b < 94 {
						pixel = tint.c
					}
					imageData.SetRGBA(x, y, pixel)
				}
			}
			bytes, e := encodeMediaPNG(imageData)
			if e != nil {
				return nil, e
			}
			stem := fmt.Sprintf("%02d", i*3+j+1)
			if e = dir.WriteFile(stem+".png", bytes, 0600); e != nil {
				return nil, e
			}
			if e = dir.WriteFile(stem+".txt", []byte("a "+tint.label+" "+shape+" on an off-white background"), 0600); e != nil {
				return nil, e
			}
		}
	}
	meta, _, e := trainingPictures(dir, "text")
	complete = e == nil
	return meta, e
}
