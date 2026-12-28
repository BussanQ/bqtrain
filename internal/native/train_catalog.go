package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var trainingRepoPart = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,95}$`)

func validTrainingRepo(id string) bool {
	parts := strings.Split(id, "/")
	if len(parts) > 2 || strings.Contains(id, "..") || strings.Contains(id, "--") {
		return false
	}
	for _, part := range parts {
		if !trainingRepoPart.MatchString(part) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, "-") ||
			strings.HasSuffix(strings.ToLower(part), ".git") {
			return false
		}
	}
	return true
}

// Search only the user-configured Hub, never a URL, filename or token from
// the search string. A rejected token may still allow public catalog access.
func (s *Service) trainingCatalog(r *http.Request, m M) (M, error) {
	kind := str(m, "kind")
	if r.Method != "POST" || kind != "models" && kind != "datasets" || r.Context().Value(limitedRemoteKey{}) == true ||
		s.member != nil && kind == "models" {
		return nil, noAccess
	}
	query := strings.TrimSpace(str(m, "query"))
	if len(query) > 193 || strings.ContainsAny(query, "\\:\n\r\x00") || strings.HasPrefix(query, "/") ||
		strings.HasPrefix(query, "~") ||
		strings.Contains(query, "../") {
		return nil, errors.New("请只输入 Hub 名称或关键词，勿输入本机路径和网址")
	}
	resolve := m["resolve"] == true
	if resolve && !validTrainingRepo(query) {
		return nil, errors.New("无效的 Hub 仓库标识，请使用名称或组织名/名称")
	}
	sort := str(m, "sort")
	switch sort {
	case "":
		sort = "downloads"
	case "downloads", "likes", "lastModified", "trendingScore":
	default:
		return nil, errors.New("不支持的仓库排序方式")
	}
	o, e := s.catalogOrigin(r, kind == "datasets")
	if e != nil {
		return nil, e
	}
	result, e := o.queryCatalog(r.Context(), query, sort, resolve)
	if e != nil {
		return nil, e
	}
	return M{"rows": result.rows, "token_rejected": result.denied, "mirror": o.endpoint != recipeHub}, nil
}

// Resolve shorthand only on explicitly online reads. Do not replace a pinned
// snapshot, reinterpret a path, or broaden any model grant or download API.
func (s *Service) trainingHubOrigin(r *http.Request, repo string, dataset bool) (modelOrigin, error) {
	if validRepo(repo) {
		return s.hubOrigin(r, repo, "huggingface", dataset)
	}
	if !validTrainingRepo(repo) || strings.Contains(repo, "/") {
		return modelOrigin{}, errors.New("无效仓库 ID")
	}
	o, err := s.catalogOrigin(r, dataset)
	if err != nil {
		return modelOrigin{}, err
	}
	result, err := o.queryCatalog(r.Context(), repo, "", true)
	if err != nil {
		return modelOrigin{}, err
	}
	o.repo = str(result.rows[0], "id")
	if !validRepo(o.repo) {
		return modelOrigin{}, errors.New("未能核对仓库标识，请从搜索结果中选择")
	}
	return o, nil
}

func (s *Service) catalogOrigin(r *http.Request, dataset bool) (modelOrigin, error) {
	if r.Context().Value(limitedRemoteKey{}) == true || s.member != nil && !dataset {
		return modelOrigin{}, noAccess
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if s.source() != "huggingface" {
		return modelOrigin{}, errors.New("当前源为 ModelScope。请切换到 Hugging Face，或先在库中下载并选择本地数据")
	}
	o := modelOrigin{source: "huggingface", endpoint: s.endpoint(), dataset: dataset}
	if !validHubEndpoint(o.endpoint) {
		return modelOrigin{}, noAccess
	}
	var e error
	o.token, e = s.auth(r, o.endpoint)
	if e != nil {
		return modelOrigin{}, e
	}
	return o, nil
}

type trainingCatalogPage struct {
	// Only for the server-side verifier. Never return raw metadata to callers.
	metadata M
	rows     []M
	denied   bool
}

func (o modelOrigin) queryCatalog(
	parent context.Context,
	query, sort string,
	resolve bool,
) (*trainingCatalogPage, error) {
	kind, endpoint, token := o.kind(), o.endpoint, o.token
	path := "/api/" + kind
	if resolve {
		path += "/" + query
	} else {
		params := url.Values{"limit": {"30"}, "sort": {sort}, "direction": {"-1"}, "full": {"true"}}
		if query != "" {
			params.Set("search", query)
		}
		path += "?" + params.Encode()
	}
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	var items []M
	denied := false
	for {
		res, e := hfGet(ctx, endpoint, path, token, 0)
		if e != nil {
			return nil, e
		}
		code := res.StatusCode
		if (code == 401 || code == 403) && token != "" && !resolve {
			res.Body.Close()
			token = ""
			denied = true
			continue
		}
		if code != 200 {
			res.Body.Close()
			switch code {
			case 401, 403, 404:
				return nil, errors.New("未找到仓库或无访问权限，请检查标识、令牌和受限模型访问授权")
			case 429:
				return nil, errors.New("Hub 请求过于频繁，请稍后重试")
			default:
				return nil, fmt.Errorf("训练目录查询失败（HTTP %d）", code)
			}
		}
		const maxSize = 12 << 20
		raw, err := io.ReadAll(io.LimitReader(res.Body, maxSize+1))
		res.Body.Close()
		if err != nil || len(raw) > maxSize {
			return nil, errors.New("训练目录响应过大或读取中断")
		}
		if resolve {
			var item M
			err = json.Unmarshal(raw, &item)
			items = []M{item}
		} else {
			err = json.Unmarshal(raw, &items)
		}
		if err != nil {
			return nil, errors.New("仓库目录格式无效")
		}
		break
	}
	results := []M{}
	seen := map[string]bool{}
	for _, entry := range items {
		id := str(entry, "id")
		if id == "" {
			id = str(entry, "modelId")
		}
		if !validTrainingRepo(id) || seen[id] {
			continue
		}
		seen[id] = true
		item := M{
			"id":      id,
			"private": entry["private"] == true,
			"gated":   entry["gated"] == true || entry["gated"] == "auto" || entry["gated"] == "manual",
		}
		for _, key := range []string{"library_name", "pipeline_tag", "lastModified"} {
			if v := str(entry, key); v != "" && len(v) <= 100 {
				item[key] = v
			}
		}
		for _, key := range []string{"downloads", "likes", "usedStorage"} {
			if v, ok := entry[key].(float64); ok && v >= 0 && v <= 1<<60 {
				item[key] = v
			}
		}
		if kind == "models" {
			if total := num(obj(entry["safetensors"]), "total"); total > 0 {
				item["parameters"] = total
				item["memory"] = trainingFootprint(total)
			}
			tags := list(entry["tags"])
			for _, tag := range []string{"peft", "gguf", "mlx", "diffusers"} {
				if entry["library_name"] == tag || hasCatalogTag(tags, tag) {
					item["format"] = tag
					break
				}
			}
		}
		results = append(results, item)
		if len(results) >= 30 {
			break
		}
	}
	if resolve && len(results) != 1 {
		return nil, errors.New("未能核对仓库标识，请从搜索结果中选择")
	}
	page := &trainingCatalogPage{rows: results, denied: denied}
	if resolve {
		page.metadata = items[0]
	}
	return page, nil
}

func hasCatalogTag(tags []any, tag string) bool {
	for _, v := range tags {
		if t, ok := v.(string); ok && strings.EqualFold(t, tag) {
			return true
		}
	}
	return false
}

func trainingFootprint(params int) M {
	if params <= 0 {
		return nil
	}
	out := M{}
	for key, bytes := range map[string]float64{"lora": 2, "qlora": 0.56, "full": 16, "cpu": 4} {
		out[key] = math.Ceil(float64(params)*bytes/(1<<30)*100) / 100
	}
	return out
}

func (s *Service) trainingLocalModels(r *http.Request) (M, error) {
	if r.Method != "GET" || r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	models := []M{}
	active := s.cache()
	for _, w := range s.inventory() {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		if w.format == "gguf" && companion(w.path) != "" {
			continue
		}
		row := w.row(active)
		caps := obj(row["capabilities"])
		var reason string
		switch {
		case s.member != nil && w.cache == "":
			reason = "成员须从当前账号的模型缓存中选择获授权的基座"
		case w.format == "diffusers":
			reason = "请在图像与视频训练中选择扩散模型"
		case w.partial:
			reason = "本地权重未下载完整"
		case w.format == "adapter":
			reason = "请选择基础模型，已有适配器可以在训练记录中恢复"
		case w.format == "gguf":
			if s.training.device != "cuda" || shards.MatchString(w.path) {
				reason = "GGUF 训练需要 CUDA、Unsloth 和单文件权重"
			}
			if info, e := w.metadata(); e != nil || info["general.type"] == "adapter" {
				reason = "此 GGUF 不是可用的基础权重"
			}
		case w.splashDraft || w.format == "drafter" || w.format == "exl3":
			reason = "当前格式不能用于基础训练"
		case w.format == "decision":
			if !nonemptyWeight(join(w.path, "joint_head.safetensors")) ||
				nonemptyWeight(join(w.path, "adapter_config.json")) {
				reason = "请选择完整的决策基座模型"
			}
		default:
			cfg := configAt(join(w.path, "config.json"))
			if parameters := trainingParameterCount(textConfig(cfg)); parameters > 0 {
				row["parameters"] = parameters
				row["memory"] = trainingFootprint(parameters)
			}
		}
		caps["can_train"] = reason == ""
		if reason != "" {
			caps["train_block_reason"] = reason
		}
		row["capabilities"] = caps
		if w.cache != "" && w.repo != "" {
			row["load_id"] = w.repo
		}
		models = append(models, row)
	}
	return M{"models": models}, nil
}

func trainingSourceID(name string) bool {
	return filepath.IsAbs(name) || validTrainingRepo(name)
}
