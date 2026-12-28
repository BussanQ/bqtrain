package native

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

// Keep verification tied to the chosen Hub while a request waits for a slot.
// Only the origin is retained, never the token or the raw Hub response.
type verifiedTrainingHub struct{ endpoint string }

func (o modelOrigin) verifyRepo(ctx context.Context, id string) (M, error) {
	if !validTrainingRepo(id) {
		return nil, errors.New("无效的 Hub 仓库标识，请使用名称或组织名/名称")
	}
	result, err := o.queryCatalog(ctx, id, "", true)
	if err != nil {
		return nil, err
	}
	info, row := result.metadata, result.rows[0]
	canonical, sha := str(row, "id"), str(info, "sha")
	if info["disabled"] == true {
		return nil, errors.New("此 Hub 仓库已停用")
	}
	if !validRepo(canonical) || !revision.MatchString(sha) {
		return nil, errors.New("Hub 未返回完整的仓库标识和版本，请核对数据源或使用本地文件")
	}
	// Public metadata for a gated repo does not prove permission to read it.
	if row["gated"] == true || row["private"] == true {
		res, e := hfGet(ctx, o.endpoint, "/api/"+o.kind()+"/"+canonical+"/auth-check", o.token, 0)
		if e != nil {
			return nil, e
		}
		res.Body.Close()
		switch res.StatusCode {
		case 200, 204:
		case 401, 403:
			return nil, errors.New("没有仓库读取权限，请检查令牌并在 Hub 接受必要的访问条款")
		case 429:
			return nil, errors.New("Hub 请求过于频繁，请稍后重试")
		default:
			return nil, fmt.Errorf("无法验证受限仓库的读取权限（HTTP %d），请核对数据源或改用本地文件", res.StatusCode)
		}
	}
	if o.dataset {
		script, payload := false, false
		for _, v := range list(info["siblings"]) {
			name := str(obj(v), "rfilename")
			if name == "" || !safeFile(name) {
				continue
			}
			if strings.HasSuffix(strings.ToLower(name), ".py") {
				script = true
			} else if datasetPayload(name) {
				payload = true
			}
		}
		if script && !payload {
			return nil, errors.New("此 Hub 数据集依赖旧版加载脚本，请先将数据转换为 Parquet、JSONL 或 CSV 再导入")
		}
	}
	return M{"id": canonical, "revision": sha, "restricted": row["gated"] == true || row["private"] == true}, nil
}

func (s *Service) verifyTrainingAccess(r *http.Request, model, dataset string) (M, *verifiedTrainingHub, error) {
	if s.member != nil || r.Context().Value(limitedRemoteKey{}) == true || !s.owner() {
		return nil, nil, noAccess
	}
	if model == "" && dataset == "" {
		return M{}, nil, nil
	}
	for _, name := range []string{model, dataset} {
		if name != "" && !validTrainingRepo(name) {
			return nil, nil, errors.New("无效的 Hub 仓库标识，请使用名称或组织名/名称")
		}
	}
	o, e := s.catalogOrigin(r, false)
	if e != nil {
		return nil, nil, e
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	report := M{}
	if model != "" {
		info, e := o.verifyRepo(ctx, model)
		if e != nil {
			return nil, nil, fmt.Errorf("模型访问检查失败：%w", e)
		}
		report["model"] = info
	}
	if dataset != "" {
		o.dataset = true
		info, e := o.verifyRepo(ctx, dataset)
		if e != nil {
			return nil, nil, fmt.Errorf("数据集访问检查失败：%w", e)
		}
		report["dataset"] = info
	}
	return report, &verifiedTrainingHub{endpoint: o.endpoint}, nil
}

func (s *Service) verifyTrainingRequest(ctx context.Context, m M) error {
	verify := m["verify_hub_sources"] == true
	delete(m, "verify_hub_sources")
	delete(m, "_verified_hub")
	delete(m, "_verified_dataset_revision")
	if !verify || s.member != nil {
		return nil
	}
	model, data := str(m, "model_name"), str(m, "hf_dataset")
	if str(m, "model_local_path") != "" || filepath.IsAbs(model) || m["trust_remote_code"] == true {
		model = ""
	}
	if str(m, "dataset_local_path") != "" {
		data = ""
	}
	if model == "" && data == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-HF-Token", str(m, "hf_token"))
	// Plain (non-streaming) cached IDs remain usable without a Hub connection.
	cached, e := s.trainingSources(req, M{"model": model, "dataset": data})
	if e != nil {
		return e
	}
	if cached["model"] == "cached" {
		model = ""
	}
	if cached["dataset"] == "cached" && m["dataset_streaming"] != true {
		data = ""
	}
	report, stamp, e := s.verifyTrainingAccess(req, model, data)
	if e != nil {
		return e
	}
	if stamp == nil {
		return nil
	}
	if model != "" && !strings.Contains(model, "/") {
		m["model_name"] = str(obj(report["model"]), "id")
	}
	if data != "" {
		item := obj(report["dataset"])
		m["hf_dataset"], m["_verified_dataset_revision"] = item["id"], item["revision"]
	}
	m["_verified_hub"] = stamp
	return nil
}
