package native

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Some Magpie builds construct a relative upstream URL on /images/generations.
// Check for the native route BEFORE submitting. Never retry a paid generation.
// The public discovery request carries neither credentials nor user content.
func (c *connection) magpieBailianPath(ctx context.Context) string {
	u := c.localMagpieOrigin()
	if u == nil {
		return ""
	}
	base := u.Path
	u.Path = "/"
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ""
	}
	res, err := mediaLocalClient.Do(req)
	if err != nil {
		return ""
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return ""
	}
	info, err := c.mediaJSONResponse(res, 64<<10)
	if err != nil || info["name"] != "magpie" || !slices.Contains(list(info["apis"]), any("/v1/magpie/native/{provider}/{path}")) {
		return ""
	}
	return strings.TrimPrefix("/v1/magpie/native/bailian/api/v1/services/aigc/multimodal-generation/generation", base)
}

func (c *connection) bailianImages(ctx context.Context, path string, m M, refs []string) ([][]byte, error) {
	count := max(1, num(m, "batch_size"))
	if count > 6 || len(refs) > 3 {
		return nil, errors.New("千问图像 3.0 每次最多生成 6 张图片，可传入最多 3 张参考图")
	}
	if str(m, "mask_image") != "" {
		return nil, errors.New("千问图像 3.0 不支持独立蒙版，请移除蒙版并在提示词中描述编辑区域")
	}
	params := M{"response_format": "b64_json", "n": count}
	if w, h := num(m, "width"), num(m, "height"); w > 0 {
		if w*h < 512*512 || w*h > 2048*2048 || max(w, h) > 8*min(w, h) {
			return nil, errors.New("千问图像 3.0 要求总像素在 512×512 到 2048×2048 之间，长边不超过短边的 8 倍")
		}
		params["size"] = fmt.Sprintf("%d*%d", w, h)
	}
	content := []M{}
	for _, src := range refs {
		ref, err := mediaReference(src, "image", "input")
		if err != nil {
			return nil, err
		}
		if len(ref.data) > 10<<20 {
			return nil, errors.New("千问图像 3.0 的每张参考图不能超过 10 MB")
		}
		content = append(content, M{"image": "data:image/png;base64," + base64.StdEncoding.EncodeToString(ref.data)})
	}
	content = append(content, M{"text": str(m, "prompt")})
	body := M{
		"model":      strings.TrimPrefix(str(m, "model"), "bailian/"),
		"input":      M{"messages": []M{{"role": "user", "content": content}}},
		"parameters": params,
	}
	res, err := c.mediaDo(ctx, path, "application/json", strings.NewReader(encode(body)))
	if err != nil {
		return nil, err
	}
	data, err := c.mediaJSONResponse(res, 128<<20)
	if err != nil {
		return nil, err
	}
	images := [][]byte{}
	for _, choice := range list(obj(data["output"])["choices"]) {
		for _, part := range list(obj(obj(choice)["message"])["content"]) {
			image := str(obj(part), "image")
			if image == "" {
				continue
			}
			if len(images) >= count {
				return nil, badReply
			}
			if !strings.HasPrefix(image, "data:image/") {
				return nil, errors.New("百炼未按请求返回内嵌图片，请先检查服务端生成记录，避免重复计费")
			}
			b, err := mediaBase64(image, mediaPictureMax)
			if err != nil {
				return nil, err
			}
			images = append(images, b)
		}
	}
	if len(images) == 0 {
		return nil, errors.New("百炼没有返回图片，请检查生成记录和内容审核结果")
	}
	return images, nil
}
