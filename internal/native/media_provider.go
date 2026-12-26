package native

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The general provider panel can merge entries from a connected Studio
// session. Local media needs only the owner's Go-managed, enabled entries.
func (s *Service) mediaProviders() ([]M, error) {
	rows, err := providerRows(s.db, " WHERE is_enabled=1 ORDER BY created_at,id")
	if err != nil {
		return nil, err
	}
	out := []M{}
	for _, p := range rows {
		if p["native"] != true {
			continue
		}
		c := connection{config: p}
		out = append(out, M{
			"id": p["id"], "display_name": p["display_name"], "provider_type": p["provider_type"], "api_type": p["api_type"],
			"native": true, "is_enabled": true, "loopback": c.mediaLoopback(),
			"models":       p["models"],
			"image_models": p["image_models"], "video_models": p["video_models"],
			"has_image_catalog": len(list(p["available_image_models"])) > 0,
			"has_video_catalog": len(list(p["available_video_models"])) > 0,
		})
	}
	return out, nil
}

func (s *Service) mediaProvider(provider, model string) (*connection, error) {
	srv, err := s.externalServer(provider, model)
	if err == pass {
		return nil, errors.New("请选择支持媒体接口的 OpenAI 兼容连接")
	}
	if err != nil {
		return nil, err
	}
	return srv.external, nil
}

// audio.cpp accepts local files in task requests. Never send such paths to
// non-loopback providers or through an ambient proxy.
func (c *connection) mediaLoopback() bool {
	u, err := url.Parse(str(c.config, "base_url"))
	if err != nil {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsLoopback()
}

var mediaLocalClient = &http.Client{Transport: &http.Transport{Proxy: nil, IdleConnTimeout: time.Minute}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type mediaProviderError struct {
	status int
	reason string
}

func (e *mediaProviderError) Error() string {
	return fmt.Sprintf("%s (HTTP %d)", e.reason, e.status)
}

// Provider errors can contain prompts, signed URLs and keys. Return only
// known diagnostics and never echo the body into the gallery or queue.
func mediaFailure(res *http.Response) error {
	defer res.Body.Close()
	status := res.StatusCode
	reason := "媒体提供商拒绝了请求，请检查模型和参数"
	switch {
	case status == 401 || status == 403:
		reason = "媒体提供商拒绝访问，请检查密钥与模型权限"
	case status == 429:
		reason = "媒体提供商限流或可用额度不足"
	case status == 404:
		reason = "媒体提供商未找到接口或模型"
	case status >= 500 || status < 400:
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		reason = "媒体提供商处理失败，请先查看服务端记录，避免重复计费"
		b, _ := io.ReadAll(io.LimitReader(res.Body, 16<<10))
		if bytes.Contains(b, []byte("unsupported protocol scheme")) {
			reason = "媒体提供商的上游地址缺少协议或协议无效，请检查提供商网关配置"
		}
	}
	return &mediaProviderError{status, reason}
}

func (c *connection) mediaDo(ctx context.Context, path, contentType string, body io.Reader) (*http.Response, error) {
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, str(c.config, "base_url")+path, body)
	if err != nil {
		return nil, errors.New("无效的提供商地址")
	}
	for k, v := range obj(c.config["extra_headers"]) {
		req.Header.Set(k, v.(string))
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	client := providerClient
	if c.mediaLoopback() {
		client = mediaLocalClient
	}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("连接媒体提供商失败，请检查网络和地址")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, mediaFailure(res)
	}
	return res, nil
}

func (c *connection) mediaJSONResponse(res *http.Response, limit int64) (M, error) {
	defer res.Body.Close()
	b, err := mediaRead(res.Body, limit)
	if err != nil {
		return nil, err
	}
	var value M
	if json.Unmarshal(b, &value) != nil || value == nil || value["error"] != nil || c.key != "" && bytes.Contains(b, []byte(c.key)) {
		return nil, badReply
	}
	return value, nil
}

type mediaUpload struct {
	key, name, mime string
	data            []byte
}

func (c *connection) mediaForm(ctx context.Context, path string, fields M, files ...mediaUpload) (*http.Response, error) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for k, v := range fields {
		if v != nil {
			if err := w.WriteField(k, fmt.Sprint(v)); err != nil {
				return nil, err
			}
		}
	}
	for _, file := range files {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf("form-data; name=%q; filename=%q", file.key, file.name))
		h.Set("Content-Type", file.mime)
		p, err := w.CreatePart(h)
		if err != nil {
			return nil, err
		}
		if _, err = p.Write(file.data); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return c.mediaDo(ctx, path, w.FormDataContentType(), &b)
}

func (s *Service) mediaProviderList(r *http.Request, p string) (any, error) {
	if r.Method != "GET" {
		return nil, errMediaRoute
	}
	id, op, _ := strings.Cut(strings.TrimPrefix(p, "providers/"), "/")
	ctx, stop := s.agentContext(r.Context(), "provider:"+id)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, err := s.mediaProvider(id, "list")
	if err != nil {
		return nil, err
	}
	if op == "speech-models" {
		return c.models(ctx)
	}
	if c.config["provider_type"] == "openai" {
		out := []M{}
		for _, name := range []string{"alloy", "ash", "ballad", "coral", "echo", "fable", "nova", "onyx", "sage", "shimmer", "verse"} {
			out = append(out, M{"id": name, "name": name})
		}
		return out, nil
	}
	res, err := c.mediaDo(ctx, "/audio/voices?model="+url.QueryEscape(r.URL.Query().Get("model")), "", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := mediaRead(res.Body, 1<<20)
	if err != nil {
		return nil, err
	}
	var raw any
	if json.Unmarshal(b, &raw) != nil || c.key != "" && bytes.Contains(b, []byte(c.key)) {
		return nil, badReply
	}
	rows := list(raw)
	if rows == nil {
		rows = list(obj(raw)["voices"])
	}
	if rows == nil {
		rows = list(obj(raw)["data"])
	}
	out := []M{}
	for _, row := range rows {
		id, ok := row.(string)
		if !ok {
			id = str(obj(row), "id")
		}
		name := str(obj(row), "name")
		if name == "" {
			name = id
		}
		if id != "" {
			out = append(out, M{"id": id, "name": name})
		}
	}
	return out, nil
}

func mediaReference(data, key, name string) (mediaUpload, error) {
	b, err := mediaBase64(data, mediaPictureMax)
	if err != nil {
		return mediaUpload{}, err
	}
	img, err := decodeMediaImage(b)
	if err != nil {
		return mediaUpload{}, err
	}
	png, err := encodeMediaPNG(img)
	if err != nil {
		return mediaUpload{}, err
	}
	return mediaUpload{key, name + ".png", "image/png", png}, nil
}

func (c *connection) generateImages(ctx context.Context, m M) ([][]byte, error) {
	count := max(1, num(m, "batch_size"))
	model := str(m, "model")
	form := M{"model": model, "prompt": str(m, "prompt"), "n": count}
	if num(m, "width") > 0 {
		form["size"] = fmt.Sprintf("%dx%d", num(m, "width"), num(m, "height"))
	}
	if !strings.HasPrefix(model, "gpt-image") {
		form["response_format"] = "b64_json"
	}
	refs := []string{}
	if src := str(m, "init_image"); src != "" {
		refs = append(refs, src)
	}
	for _, item := range list(m["reference_images"]) {
		if ref, ok := item.(string); ok {
			refs = append(refs, ref)
		}
	}
	if len(refs) > 16 {
		return nil, errors.New("一次最多传入 16 张参考图")
	}
	if len(list(m["loras"])) != 0 || m["controlnet"] != nil || m["hires"] != nil {
		return nil, errors.New("在线图像接口不支持本机 LoRA、ControlNet 或高分辨率修复")
	}
	if model == "bailian/qwen-image-3.0-pro" {
		if path := c.magpieBailianPath(ctx); path != "" {
			return c.bailianImages(ctx, path, m, refs)
		}
	}
	var res *http.Response
	var err error
	if len(refs) == 0 {
		if str(m, "mask_image") != "" {
			return nil, errors.New("蒙版需要原图")
		}
		res, err = c.mediaDo(ctx, "/images/generations", "application/json", strings.NewReader(encode(form)))
	} else {
		files := []mediaUpload{}
		key := "image"
		if len(refs) > 1 {
			key = "image[]"
		}
		var total int
		for i, data := range refs {
			ref, e := mediaReference(data, key, fmt.Sprintf("input-%d", i))
			if e != nil {
				return nil, e
			}
			total += len(ref.data)
			if total > mediaPictureMax {
				return nil, errMediaSize
			}
			files = append(files, ref)
		}
		if mask := str(m, "mask_image"); mask != "" {
			ref, e := mediaReference(mask, "mask", "mask")
			if e != nil {
				return nil, e
			}
			files = append(files, ref)
		}
		res, err = c.mediaForm(ctx, "/images/edits", form, files...)
	}
	if err != nil {
		return nil, err
	}
	body, err := c.mediaJSONResponse(res, 128<<20)
	if err != nil {
		return nil, err
	}
	data := list(body["data"])
	if len(data) == 0 || len(data) > count {
		return nil, badReply
	}
	images := [][]byte{}
	for _, row := range data {
		encoded := str(obj(row), "b64_json")
		if encoded == "" {
			return nil, errors.New("图片服务须返回 b64_json 图像，未访问响应中的外部地址")
		}
		b, err := mediaBase64(encoded, mediaPictureMax)
		if err != nil {
			return nil, err
		}
		images = append(images, b)
	}
	return images, nil
}

func (c *connection) generateVideo(ctx context.Context, m M, dir string, progress func(float64)) (string, error) {
	form := M{"model": m["model"], "prompt": m["prompt"]}
	if num(m, "width") > 0 {
		form["size"] = fmt.Sprintf("%dx%d", num(m, "width"), num(m, "height"))
	}
	if seconds := num(m, "seconds"); seconds > 0 && seconds <= 120 {
		form["seconds"] = strconv.Itoa(seconds)
	} else if m["seconds"] != nil {
		return "", errors.New("视频时长须为 1 至 120 秒")
	} else if frames := num(m, "num_frames"); frames > 0 {
		fps := num(m, "fps")
		if fps < 1 || frames%fps != 0 {
			return "", errors.New("在线视频需要整数秒，请让帧数为帧率的整数倍")
		}
		form["seconds"] = strconv.Itoa(frames / fps)
	}
	files := []mediaUpload{}
	if data := str(m, "first_frame"); data != "" {
		img, err := mediaReference(data, "input_reference", "first-frame")
		if err != nil {
			return "", err
		}
		files = append(files, img)
	}
	if m["last_frame"] != nil || m["continuation_video"] != nil || m["reference_videos"] != nil || m["reference_audios"] != nil || m["reference_images"] != nil {
		return "", errors.New("当前在线视频接口仅支持首帧参考图")
	}
	res, err := c.mediaForm(ctx, "/videos", form, files...)
	if err != nil {
		return "", err
	}
	job, err := c.mediaJSONResponse(res, 1<<20)
	if err != nil {
		return "", err
	}
	id := str(job, "id")
	if !mediaID.MatchString(id) {
		return "", badReply
	}
	for job["status"] != "completed" {
		switch job["status"] {
		case "queued", "in_progress", "running", "pending":
			progress(min(0.99, max(0, mediaFloat(job, "progress", 0)/100)))
		default:
			return "", errors.New("在线视频任务未完成，请查看服务商记录")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(2 * time.Second):
		}
		res, err = c.mediaDo(ctx, "/videos/"+id, "", nil)
		if err != nil {
			return "", err
		}
		job, err = c.mediaJSONResponse(res, 1<<20)
		if err != nil {
			return "", err
		}
		if str(job, "id") != id {
			return "", badReply
		}
	}
	res, err = c.mediaDo(ctx, "/videos/"+id+"/content", "", nil)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	return mediaTemp(dir, "result.mp4", res.Body, mediaVideoMax)
}
